package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"edo/internal/access"
	"edo/internal/config"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"

	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"gorm.io/gorm"
)

// 真实引擎测试需要事先准备 alpine:3.20 和 alpine:3.22，部署阶段仅使用已核实的本地镜像 ID。
func TestDockerMultiPipelineInstanceIsolation(t *testing.T) {
	if os.Getenv("EDO_TEST_DOCKER_INTEGRATION") != "1" {
		t.Skip("未启用真实 Docker 集成测试")
	}
	service, db, endpointID := newDeploymentTestService(t)
	service.docker = dockerengine.NewService(db, nil, config.Runtime{ConnectTimeout: 10 * time.Second, RequestTimeout: 60 * time.Second})
	socket := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if socket == "" {
		host, err := exec.Command("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
		if err != nil {
			t.Fatal(err)
		}
		socket = strings.TrimSpace(string(host))
	}
	if !strings.HasPrefix(socket, "unix:///") {
		t.Fatal("测试需要本机 Docker 套接字")
	}
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpointID).Update("host", socket).Error; err != nil {
		t.Fatal(err)
	}
	docker := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, "docker", append([]string{"--host", socket}, args...)...).Output()
		if err != nil {
			t.Fatalf("Docker 验证失败: %v %s", err, output)
		}
		return strings.TrimSpace(string(output))
	}
	v1 := docker("image", "inspect", "--format", "{{.Id}}", "alpine:3.20")
	v2 := docker("image", "inspect", "--format", "{{.Id}}", "alpine:3.22")
	if !dockerengine.IsValidImageID(v1) || !dockerengine.IsValidImageID(v2) || v1 == v2 {
		t.Fatal("需要两个不同的本地 Alpine 镜像")
	}
	inspect := func(name string) string {
		return docker("inspect", "--format", `{{.Id}} {{.State.StartedAt}} {{.Image}} {{.State.Running}} {{index .Config.Labels "edo.deployment.id"}}`, name)
	}
	cleanup := func(targetID string) {
		for _, id := range strings.Fields(docker("ps", "-aq", "--no-trunc", "--filter", "label=edo.deployment.target.id="+targetID)) {
			docker("rm", "-f", id)
		}
	}
	verifyMultiPipelineInstances(t, service, db, endpointID, v1, v2, inspect, cleanup)
}

// 同一主机上，独立部署方案和不同应用各自隔离；同一应用复用同一方案时更新原实例。
func verifyMultiPipelineInstances(t *testing.T, service *Service, db *gorm.DB, endpointID, v1, v2 string, inspect func(string) string, cleanup func(string)) {
	t.Helper()
	appName := "edo-it-" + uuid.NewString()[:12]
	app := model.Application{ID: deploymentTestApplicationID, Name: appName, RepositoryID: "repo", IsActive: true}
	peer := model.Application{ID: uuid.NewString(), Name: appName + "-api", RepositoryID: "repo", IsActive: true}
	target := model.DeploymentTarget{
		ID: uuid.NewString(), ProjectID: database.DefaultProjectID(database.DefaultDepartmentID), DepartmentID: database.DefaultDepartmentID,
		Name: "同主机多实例", Platform: model.DeploymentDocker, RuntimeID: endpointID, HostID: dockerTestHostID, EnvironmentID: dockerTestEnvironmentID, RolloutTimeout: 240, IsActive: true,
	}
	for _, item := range []any{
		&target,
		&model.GitRepository{ID: "repo", Name: "demo", IsActive: true},
		&app, &peer,
	} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	if cleanup != nil {
		t.Cleanup(func() { cleanup(target.ID) })
	}
	configureDeploymentAuthorizationTestActor(t, db, target.ProjectID, target.DepartmentID, "operator", access.PermissionContainerRestart)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{
		ProjectID: target.ProjectID, DepartmentID: target.DepartmentID, UserID: "operator",
	})
	config, err := dockerengine.NormalizeContainerConfig(model.DockerContainerConfig{Command: []string{"sh", "-c", "trap 'exit 0' TERM; while :; do sleep 1; done"}})
	if err != nil {
		t.Fatal(err)
	}
	type binding struct{ workflowID, planID, name, appID, appName, lane, branch string }
	newPlan := func(lane string) string {
		t.Helper()
		plan := model.DeploymentPlan{ID: uuid.NewString(), Name: lane, Kind: model.DeploymentPlanDocker, DeploymentTargetID: target.ID, DockerConfig: config, IsActive: true}
		if err := db.Create(&plan).Error; err != nil {
			t.Fatal(err)
		}
		return plan.ID
	}
	bind := func(application model.Application, planID, lane, branch string) binding {
		t.Helper()
		workflow := model.ReleaseWorkflow{ID: uuid.NewString(), Name: lane, ApplicationID: application.ID, IsActive: true,
			Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{{ID: "deploy-" + branch, Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentPlanID: planID}}}}},
		}
		if err := db.Create(&workflow).Error; err != nil {
			t.Fatal(err)
		}
		name, err := ResolveDockerWorkloadName("", application.Name, application.ID, planID, target.ID)
		if err != nil {
			t.Fatal(err)
		}
		return binding{workflow.ID, planID, name, application.ID, application.Name, lane, branch}
	}
	release := func(b binding, imageID string) *model.DeploymentRecord {
		t.Helper()
		t.Log("发布", b.name)
		runID := uuid.NewString()
		nodeID := "deploy-" + b.branch
		snapshot := fmt.Sprintf(`{"authority_id":"operator","workflow_name":"%s快照","stages":[{"tasks":[{"id":"%s","name":"部署%s"}]}]}`, b.lane, nodeID, b.branch)
		if err := db.Create(&model.PipelineRun{ID: runID, WorkflowID: b.workflowID, ApplicationID: b.appID,
			Ref: "refs/heads/" + b.branch, CreatedBy: "operator", WorkflowSnapshot: snapshot}).Error; err != nil {
			t.Fatal(err)
		}
		record, err := service.RequestSnapshotAndRun(ctx, "operator", target, RequestInput{
			TargetID: target.ID, ApplicationID: b.appID, ApplicationName: b.appName, PipelineRunID: runID,
			WorkflowNodeID: nodeID, DeploymentPlanID: b.planID, PlanKind: model.DeploymentPlanDocker,
			DockerConfig: config, DockerConfigDigest: model.DockerContainerConfigDigest(config),
			Image: "edo.local/" + b.appName + ":" + b.branch, ExpectedImageID: imageID,
		})
		if err != nil || record.Status != model.DeploymentSucceeded || record.WorkloadName != b.name {
			t.Fatalf("发布失败或未命中独立实例: %v %v", err, b)
		}
		return record
	}
	test := bind(app, newPlan("测试"), "测试", "main")
	prod := bind(app, newPlan("生产"), "生产", "main")
	shared := bind(peer, test.planID, "接口发布", "main")
	hotfix := bind(peer, test.planID, "接口修复", "hotfix")
	first := release(test, v1)
	other := release(prod, v2)
	untouched := inspect(prod.name)
	if !strings.HasSuffix(untouched, v2+" true "+other.ID) {
		t.Fatal("生产实例部署不正确")
	}
	before := inspect(test.name)
	state, err := service.ControlRuntime(ctx, first.ID, "operator", RuntimeControlInput{Action: "restart"})
	if err != nil || !state.Running || state.Name != test.name || inspect(test.name) == before || inspect(prod.name) != untouched {
		t.Fatalf("重启未隔离: %v", err)
	}
	second := release(test, v2)
	if !strings.HasSuffix(inspect(test.name), v2+" true "+second.ID) || inspect(prod.name) != untouched {
		t.Fatal("更新影响了其他实例")
	}
	if _, err := service.ControlRuntime(ctx, first.ID, "operator", RuntimeControlInput{Action: "restart"}); !errors.Is(err, ErrDeploymentNotCurrent) {
		t.Fatalf("旧记录仍可操作: %v", err)
	}
	rollbackToFirst := func(second, first *model.DeploymentRecord) *model.DeploymentRecord {
		t.Helper()
		preview, err := service.RollbackPreview(ctx, second.ID)
		if err != nil || !preview.CanRollback || preview.TargetImageID != v1 {
			t.Fatalf("不能回退到测试实例首版: %v %+v", err, preview)
		}
		if len(preview.History) != 1 || preview.History[0].DeploymentID != first.ID {
			t.Errorf("回退历史混入其他流水线实例: %+v", preview.History)
		}
		rollback, err := service.RollbackChecked(ctx, second.ID, "operator", RollbackConfirmation{ExpectedCurrentImage: preview.CurrentImage, ExpectedTargetImage: preview.TargetImage, ExpectedSourceUpdatedAt: preview.SourceUpdatedAt})
		if err != nil {
			t.Fatal(err)
		}
		if err := service.Run(ctx, rollback.ID); err != nil {
			t.Fatal(err)
		}
		return rollback
	}
	rollback := rollbackToFirst(second, first)
	if !strings.HasSuffix(inspect(test.name), v1+" true "+rollback.ID) || inspect(prod.name) != untouched {
		t.Fatal("回退未恢复原镜像或影响其他实例")
	}
	checkLocations := func(want map[string]binding) {
		t.Helper()
		locations, err := service.ListApplicationLocations(ctx)
		if err != nil || len(locations) != len(want) {
			t.Fatalf("应保留 %d 个独立实例，实际 %d，错误 %v", len(want), len(locations), err)
		}

		for _, row := range locations {
			b, ok := want[row.ID]
			if !ok || row.WorkflowID != b.workflowID || row.ApplicationID != b.appID || row.Ref != "refs/heads/"+b.branch ||
				row.WorkflowName != b.lane+"快照" || row.TaskName != "部署"+b.branch || row.WorkloadName != b.name {
				t.Fatalf("实例归属有误：%s %s %s %s %s，预期 %s %s", row.ID, row.WorkflowID, row.Ref, row.WorkloadName, row.WorkflowName, b.lane, b.branch)
			}
			delete(want, row.ID)
		}
	}
	checkLocations(map[string]binding{rollback.ID: test, other.ID: prod})

	// 另一个应用共用测试方案。两条不同分支的流水线交替发布到该应用的同一个容器。
	stable := inspect(test.name)
	initial := release(shared, v1)
	checkLocations(map[string]binding{rollback.ID: test, other.ID: prod, initial.ID: shared})
	patched := release(hotfix, v2)
	if shared.name != hotfix.name || !strings.HasSuffix(inspect(shared.name), v2+" true "+patched.ID) || inspect(test.name) != stable || inspect(prod.name) != untouched {
		t.Fatal("同一方案交替发布时没有精确更新目标应用")
	}
	checkLocations(map[string]binding{rollback.ID: test, other.ID: prod, patched.ID: hotfix})
	restored := rollbackToFirst(patched, initial)
	if !strings.HasSuffix(inspect(shared.name), v1+" true "+restored.ID) || inspect(test.name) != stable || inspect(prod.name) != untouched {
		t.Fatal("复用方案回退时未恢复原镜像或影响其他应用")
	}
	checkLocations(map[string]binding{rollback.ID: test, other.ID: prod, restored.ID: shared})
}

// 只模拟 Docker API。运行授权、数据库、发布、控制、回退、容器标签和镜像身份均经过真实服务代码。
func TestDockerMultiPipelineInstanceIsolationWithEngineAPI(t *testing.T) {
	service, db, endpointID := newDeploymentTestService(t)
	v1, v2 := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	var mu sync.Mutex
	containers := map[string]*container.InspectResponse{}
	find := func(name string) *container.InspectResponse {
		for _, c := range containers {
			if c.ID == name || c.Name == "/"+name {
				return c
			}
		}
		return nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("API-Version", "1.53")
		w.Header().Set("OSType", "linux")
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		respond := func(status int, v any) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(v) }
		if _, path, ok := strings.Cut(r.URL.Path, "/images/"); ok && r.Method == http.MethodGet {
			id := strings.TrimSuffix(path, "/json")
			if id == v1 || id == v2 {
				respond(200, map[string]string{"Id": id})
				return
			}
		}
		_, path, _ := strings.Cut(r.URL.Path, "/containers/")
		key, action, _ := strings.Cut(path, "/")
		if r.Method == http.MethodPost && key == "create" {
			name := r.URL.Query().Get("name")
			var cfg container.Config
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil || name == "" || find(name) != nil || cfg.Image != v1 && cfg.Image != v2 {
				respond(409, map[string]string{"message": "无效的容器配置"})
				return
			}
			id := strings.ReplaceAll(uuid.NewString(), "-", "")
			containers[id] = &container.InspectResponse{ID: id, Image: cfg.Image, Name: "/" + name, Config: &cfg, HostConfig: &container.HostConfig{}, State: &container.State{Status: container.StateCreated}}
			respond(201, map[string]string{"Id": id})
			return
		}
		c := find(key)
		if r.Method == http.MethodGet && action == "json" {
			if c == nil {
				respond(404, map[string]string{"message": "容器不存在"})
				return
			}
			respond(200, c)
			return
		}
		if c == nil || key != c.ID {
			t.Errorf("写操作未使用精确的容器身份: %s", r.URL.Path)
			w.WriteHeader(409)
			return
		}
		switch r.Method + " " + action {
		case "POST start", "POST restart":
			c.State = &container.State{Status: container.StateRunning, Running: true, StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Health: &container.Health{Status: container.Healthy}}
		case "POST stop":
			c.State = &container.State{Status: container.StateExited}
		case "POST rename":
			c.Name = "/" + r.URL.Query().Get("name")
		case "DELETE ":
			delete(containers, key)
		default:
			t.Errorf("意外 Docker 请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpointID).Update("host", server.URL).Error; err != nil {
		t.Fatal(err)
	}
	inspect := func(name string) string {
		mu.Lock()
		defer mu.Unlock()
		c := find(name)
		if c == nil {
			t.Fatalf("未找到实例 %s", name)
		}
		return fmt.Sprintf("%s %s %s %t %s", c.ID, c.State.StartedAt, c.Image, c.State.Running, c.Config.Labels["edo.deployment.id"])
	}
	verifyMultiPipelineInstances(t, service, db, endpointID, v1, v2, inspect, nil)
}

// 同名容器已被其他发布替换时，旧实例的重启和删除都不能落到新容器上。
func TestDockerMultiPipelineStaleOwnership(t *testing.T) {
	service, db, endpointID := newDeploymentTestService(t)
	source := model.DeploymentRecord{
		ID: "old-deployment", TargetID: "shared-target", TargetName: "同名容器", Platform: model.DeploymentDocker,
		RuntimeID: endpointID, WorkloadName: "demo", RolloutTimeout: 120, Operation: model.DeploymentRelease,
		Status: model.DeploymentSucceeded, DeploymentPlanKind: model.DeploymentPlanDocker, DeploymentPlanID: "plan",
	}
	daemon := completeDockerRollbackSource(t, service, db, endpointID, &source)
	configureDeploymentAuthorizationTestActor(t, db, source.ProjectID, source.DepartmentID, "operator", access.PermissionContainerRestart)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: source.ProjectID, DepartmentID: source.DepartmentID, UserID: "operator"})
	daemon.mu.Lock()
	daemon.deploymentID = "another-deployment"
	daemon.mu.Unlock()
	if _, err := service.ControlRuntime(ctx, source.ID, "operator", RuntimeControlInput{Action: "restart"}); !errors.Is(err, ErrRuntimeControlFailed) {
		t.Fatalf("错位重启未拦截: %v", err)
	}
	if err := service.RemoveRuntime(ctx, source.ID, "operator"); !errors.Is(err, ErrRuntimeRemovalFailed) {
		t.Fatalf("错位删除未拦截: %v", err)
	}
	if daemon.writes.Load() != 0 {
		t.Fatal("其他发布的同名容器收到了写请求")
	}
}
