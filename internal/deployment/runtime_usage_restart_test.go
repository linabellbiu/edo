package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"edo/internal/access"
	"edo/internal/cache"
	"edo/internal/database"
	"edo/internal/model"
)

func TestRuntimeUsageRestartRestoresOnlyAuthorizedDockerGeneration(t *testing.T) {
	base, db, endpoint := newDeploymentTestService(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const guest, guestProject = "usage-viewer", "usage-shared-project"
	const dept = database.DefaultDepartmentID
	ownerProject := database.DefaultProjectID(dept)
	for project, user := range map[string]string{ownerProject: "operator", guestProject: guest} {
		configureDeploymentAuthorizationTestActor(t, db, project, dept, user, "application.read", access.PermissionDeploymentRead, access.PermissionClusterRead)
	}
	app := model.Application{ID: "usage-app", Name: "usage_app", RepositoryID: "usage-repo", IsActive: true}
	assignment := model.ApplicationProjectAssignment{ID: "usage-assignment", ApplicationID: app.ID, TargetProjectID: guestProject}
	target := model.DeploymentTarget{Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: endpoint, WorkloadName: "web"}
	node := model.WorkflowNode{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{Kind: model.DeploymentPlanDocker, DeploymentTarget: &target}}}
	flow := model.ReleaseWorkflow{ID: "usage-flow", Name: "usage_flow", ApplicationID: app.ID, IsActive: true, Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{node}}}}
	run := model.PipelineRun{ID: "usage-run", WorkflowID: flow.ID, ApplicationID: app.ID}
	planID, targetID := model.InlineDeploymentIdentity(flow.ID, node.ID)
	record := model.DeploymentRecord{ID: "usage-deployment", ApplicationID: app.ID, PipelineRunID: run.ID, WorkflowNodeID: node.ID, DeploymentPlanID: planID,
		TargetID: targetID, Platform: target.Platform, DeploymentPlanKind: model.DeploymentPlanDocker, RuntimeID: endpoint, HostID: target.HostID,
		WorkloadName: target.WorkloadName, Status: model.DeploymentSucceeded, RequestedBy: "operator"}
	for _, resource := range []any{&model.GitRepository{ID: app.RepositoryID, Name: "usage_repo"}, &app, &assignment, &flow, &run, &record} {
		must(db.Create(resource).Error)
	}
	reader := func(project, user string) context.Context {
		var actor model.User
		must(db.First(&actor, "uuid = ?", user).Error)
		return WithLocationReader(database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: project, DepartmentID: dept, UserID: user}), &actor)
	}
	owner, shared := reader(ownerProject, "operator"), reader(guestProject, guest)
	now := time.Now().UTC()
	original, replacement := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var phase, requests atomic.Int32
	samples := []model.RuntimeUsageSample{
		{At: now.Add(-45 * time.Second), CPUMillicores: 20, MemoryBytes: 1024},
		{At: now.Add(-20 * time.Second), CPUMillicores: 20, MemoryBytes: 2048},
		{At: now.Add(-time.Second), CPUMillicores: 20, MemoryBytes: 4096},
	}
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		stage := phase.Load()
		id := original
		if stage == 2 {
			id = replacement
		}
		p := samples[stage]
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.54")
		case strings.HasSuffix(r.URL.Path, "/containers/web/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": id, "Name": "/web", "Config": map[string]any{"Labels": map[string]string{"edo.managed": "true", "edo.deployment.id": record.ID, "edo.deployment.target.id": targetID}},
				"State": map[string]any{"Running": true, "Status": "running", "StartedAt": now.Add(-3 * time.Hour)},
			})
		case strings.HasSuffix(r.URL.Path, "/containers/"+id+"/stats"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": id, "read": p.At, "preread": p.At.Add(-time.Second),
				"cpu_stats":    map[string]any{"cpu_usage": map[string]uint64{"total_usage": 2}, "online_cpus": 1, "system_cpu_usage": 100},
				"precpu_stats": map[string]any{"cpu_usage": map[string]uint64{"total_usage": 1}, "system_cpu_usage": 50},
				"memory_stats": map[string]uint64{"usage": p.MemoryBytes},
			})
		default:
			t.Errorf("意外 Docker 请求: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer docker.Close()
	must(db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpoint).Update("host", docker.URL).Error)

	// 服务、进程内快照和 Redis 连接完全独立，只共用数据库、模拟 Docker 和历史存储。
	store := miniredis.RunT(t)
	start := func() *Service {
		client := redis.NewClient(&redis.Options{Addr: store.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		s := NewService(db, base.docker, nil, nil, nil, "", base.logger)
		s.ConfigureUsageHistory(client, "edo:test:usage-restart")
		return s
	}
	collect := func(s *Service, stage int32) (string, *RuntimeState) {
		t.Helper()
		phase.Store(stage)
		current, err := s.currentDeployment(owner, record.ID)
		must(err)
		key, err := s.runtimeSnapshotKey(owner, current)
		must(err)
		before, _ := s.runtimeSnapshots.Get(key, time.Now())
		state, err := s.readRuntimeState(owner, current)
		must(err)
		if _, ok := s.publishRuntimeSample(key, before, state); !ok || state.usageGeneration == "" {
			t.Fatal("未采集到当前容器的启动身份")
		}
		s.collectDockerUsage(owner, current, key, state)
		return key, state
	}
	read := func(s *Service, ctx context.Context, minutes int) *RuntimeState {
		t.Helper()
		before := requests.Load()
		state, status, err := s.CachedRuntimeStateForUsage(ctx, record.ID, minutes)
		must(err)
		if state == nil || status.State != cache.SnapshotOK || requests.Load() != before {
			t.Fatalf("读取历史不应重新请求 Docker: %+v %+v", state, status)
		}
		return state
	}
	check := func(state *RuntimeState, expected ...model.RuntimeUsageSample) {
		t.Helper()
		if state.Usage == nil || state.Usage.State != cache.SnapshotOK || !slices.Equal(state.Usage.Samples, expected) {
			t.Fatalf("历史与实际采样不符: got=%+v want=%+v", state.Usage, expected)
		}
	}
	first := start()
	key, initial := collect(first, 0)
	check(read(first, owner, 60), samples[0])
	series := dockerUsageKey(key, initial)
	older := model.RuntimeUsageSample{At: now.Add(-2 * time.Hour), CPUMillicores: 10, MemoryBytes: 512}
	must(first.usageHistory.write(owner, series, older, older.At))

	second := start()
	if state, status, err := second.CachedRuntimeStateForUsage(owner, record.ID, 180); err != nil || state != nil || status.State != cache.SnapshotPending {
		t.Fatalf("未核实当前容器前不应从历史猜测运行状态: %+v %+v %v", state, status, err)
	}
	currentKey, current := collect(second, 1)
	if dockerUsageKey(currentKey, current) != series {
		t.Fatal("同一容器在服务重建后丢失原身份")
	}
	check(read(second, owner, 60), samples[0], samples[1])
	check(read(second, owner, 180), older, samples[0], samples[1])
	view := read(second, shared, 180)
	check(view, older, samples[0], samples[1])
	if view.ResourceID != "" || view.RuntimeID != "" || len(view.Services) > 0 {
		t.Fatal("共享历史泄露了原项目的容器身份")
	}
	denied := func() {
		t.Helper()
		if state, _, err := second.CachedRuntimeStateForUsage(shared, record.ID, 180); state != nil || !errors.Is(err, ErrDeploymentNotFound) {
			t.Fatalf("撤权后仍能读取持久历史: %+v %v", state, err)
		}
	}
	must(db.Delete(&assignment).Error)
	denied()
	must(db.Create(&assignment).Error)
	check(read(second, shared, 180), older, samples[0], samples[1])
	must(db.Where("project_id = ? AND user_id = ?", guestProject, guest).Delete(&model.ProjectMember{}).Error)
	denied()
	restriction := model.ProjectInfrastructureAuthorization{ProjectID: ownerProject}
	must(db.Create(&restriction).Error)
	if read(second, owner, 180).Usage != nil {
		t.Fatal("撤销主机授权后仍能读取持久历史")
	}
	must(db.Where("project_id = ?", ownerProject).Delete(&model.ProjectInfrastructureAuthorization{}).Error)
	check(read(second, owner, 180), older, samples[0], samples[1])

	// 在上一轮采样返回前收到控制回执，旧值不得恢复或继续写入存储。
	second.saveControlSnapshot(owner, &record, currentKey, current)
	if pending := read(second, owner, 180).Usage; pending == nil || pending.State != cache.SnapshotPending || len(pending.Samples) != 0 {
		t.Fatalf("控制完成后未等待新采样: %+v", pending)
	}
	late := model.RuntimeUsageSample{At: now, CPUMillicores: 999, MemoryBytes: 9999}
	second.recordUsage(owner, series, late, currentKey, current)
	raw, err := second.usageHistory.read(owner, series, now.Add(-time.Hour), now, false)
	must(err)
	if !slices.Equal(raw, samples[:2]) {
		t.Fatalf("迟到样本已写入历史: %+v", raw)
	}
	peaks, err := second.usageHistory.read(owner, series, now.Add(-3*time.Hour), now, true)
	must(err)
	if !slices.Contains(peaks, older) || slices.Contains(peaks, late) {
		t.Fatalf("迟到样本污染了长期历史: %+v", peaks)
	}
	nextKey, next := collect(second, 2)
	if next.ResourceID != replacement || dockerUsageKey(nextKey, next) == series {
		t.Fatal("同名替换容器未切换历史身份")
	}
	check(read(second, owner, 180), samples[2])
}
