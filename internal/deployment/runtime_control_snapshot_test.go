package deployment

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"edo/internal/access"
	"edo/internal/cache"
	"edo/internal/model"
)

func TestDockerControlPublishesStateAndDiscardsLateSnapshots(t *testing.T) {
	f := newRuntimeAuthorizationFixture(t, model.DeploymentDocker)
	configureDeploymentAuthorizationTestActor(t, f.db, f.record.ProjectID, f.record.DepartmentID, "operator",
		access.PermissionDeploymentRead, access.PermissionClusterRead, access.PermissionContainerStop, access.PermissionContainerRestart)
	id := strings.Repeat("e", 64)
	var running atomic.Bool
	running.Store(true)
	var reads atomic.Int32
	statsStarted := make(chan struct{})
	finishStats := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.54")
		case strings.HasSuffix(r.URL.Path, "/stats"):
			close(statsStarted)
			select {
			case <-finishStats:
			case <-r.Context().Done():
				return
			}
			now := time.Now().UTC()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": id, "read": now, "preread": now.Add(-time.Second),
				"cpu_stats":    map[string]any{"cpu_usage": map[string]uint64{"total_usage": 2}, "online_cpus": 1, "system_cpu_usage": 100},
				"precpu_stats": map[string]any{"cpu_usage": map[string]uint64{"total_usage": 1}, "system_cpu_usage": 50},
				"memory_stats": map[string]uint64{"usage": 4096},
			})
		case strings.HasSuffix(r.URL.Path, "/json"):
			reads.Add(1)
			active := running.Load()
			status := "exited"
			if active {
				status = "running"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": id, "Name": "/" + f.record.WorkloadName,
				"Config": map[string]any{"Labels": map[string]string{"edo.managed": "true", "edo.deployment.id": f.record.ID, "edo.deployment.target.id": f.record.TargetID}},
				"State":  map[string]any{"Status": status, "Running": active, "Health": map[string]string{"Status": "healthy"}},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/stop"):
			running.Store(false)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			running.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("意外访问 %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	defer close(finishStats)
	if err := f.db.Model(&model.DockerEndpoint{}).Where("uuid = ?", f.record.RuntimeID).Update("host", server.URL).Error; err != nil {
		t.Fatal(err)
	}
	s := f.service
	// 快照键包含更新时间。与后台采集一致，使用数据库实际保存的时间精度。
	record, err := s.currentDeployment(f.ctx, f.record.ID)
	if err != nil {
		t.Fatal(err)
	}
	key := s.controlSnapshotKey(f.ctx, record)
	initial, err := s.readRuntimeState(f.ctx, record)
	if err != nil || len(initial.usageContainers) != 1 {
		t.Fatal("读取运行容器失败", err)
	}
	s.runtimeSnapshots.Put(key, initial, time.Now())
	oldKey := dockerUsageKey(key, initial)
	s.saveUsage(oldKey, model.RuntimeUsageSample{At: time.Now().Add(-time.Second), CPUMillicores: 12}, time.Now())
	check := func(active bool, usage string) {
		t.Helper()
		before := reads.Load()
		state, status, err := s.CachedRuntimeState(f.ctx, f.record.ID)
		if err != nil || state == nil || status.State != cache.SnapshotOK || state.Running != active || state.ResourceID != id || reads.Load() != before {
			t.Fatalf("缓存未复用操作回执或额外请求 Docker: %+v %+v %v", state, status, err)
		}
		if usage == "" && state.Usage != nil || usage != "" && (state.Usage == nil || state.Usage.State != usage) {
			t.Fatalf("操作后显示了错误用量: %+v", state.Usage)
		}
	}
	check(true, cache.SnapshotOK)
	done := make(chan struct{})
	go func() { defer close(done); s.collectDockerUsage(f.ctx, record, key, initial) }()
	select {
	case <-statsStarted:
	case <-f.ctx.Done():
		t.Fatal("未开始旧容器指标采集")
	}
	plan, err := s.ContainerControlPreview(f.ctx, f.record.ID, id, "operator", "stop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ControlContainer(f.ctx, f.record.ID, id, "operator", "stop", ContainerControlConfirmation{Digest: plan.Digest}); err != nil {
		t.Fatal(err)
	}
	check(false, "")
	for _, late := range []*RuntimeState{nil, initial} {
		if _, ok := s.publishRuntimeSample(key, initial, late); ok {
			t.Fatal("停止前的采集覆盖了回执")
		}
	}
	check(false, "")
	stopped, _ := s.runtimeSnapshots.Get(key, time.Now())
	if _, err = s.ControlRuntime(f.ctx, f.record.ID, "operator", RuntimeControlInput{Action: "restart"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.publishRuntimeSample(key, stopped, stopped); ok {
		t.Fatal("旧的已停止状态覆盖了重启回执")
	}
	check(true, cache.SnapshotPending)
	select {
	case finishStats <- struct{}{}:
	case <-f.ctx.Done():
		t.Fatal("指标采集未等到容器控制完成")
	}
	<-done
	if history := s.cachedUsage(oldKey, cache.SnapshotOK, 60, time.Now().UTC()); len(history.Samples) != 1 || history.State != cache.SnapshotOK {
		t.Fatalf("旧指标不应回填: %+v", history)
	}
	check(true, cache.SnapshotPending)
	current, _ := s.runtimeSnapshots.Get(key, time.Now())
	fresh, err := s.readRuntimeState(f.ctx, record)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.publishRuntimeSample(key, current, fresh); !ok {
		t.Fatal("启动后的新采集未被接收")
	}
	s.saveUsage(dockerUsageKey(key, fresh), model.RuntimeUsageSample{At: time.Now(), CPUMillicores: 42}, time.Now())
	check(true, cache.SnapshotOK)
}

func TestComposeControlsPublishCurrentScope(t *testing.T) {
	f := newContainerControlFixture(t)
	configureDeploymentAuthorizationTestActor(t, f.db, f.record.ProjectID, f.record.DepartmentID, "operator", access.PermissionClusterRead, access.PermissionContainerStop, access.PermissionContainerRestart)
	s := f.service
	id := strings.Repeat("a", 64)
	plan, err := s.ContainerControlPreview(f.ctx, f.record.ID, id, "operator", "stop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ControlContainer(f.ctx, f.record.ID, id, "operator", "stop", ContainerControlConfirmation{Digest: plan.Digest}); err != nil {
		t.Fatal(err)
	}
	check := func(want string, live int) {
		t.Helper()
		state, status, err := s.CachedRuntimeState(f.ctx, f.record.ID)
		if err != nil || state == nil || status.State != cache.SnapshotOK || state.State != want || len(state.usageContainers) != live || live == 0 && state.Usage != nil {
			t.Fatalf("Compose 运行范围不准确: %+v %+v %v", state, status, err)
		}
	}
	check("partial", 2)
	for _, action := range []string{"stop", "restart"} {
		if _, err = s.ControlRuntime(f.ctx, f.record.ID, "operator", RuntimeControlInput{Action: action}); err != nil {
			t.Fatal(err)
		}
		if action == "stop" {
			check("exited", 0)
		} else {
			check("running", 3)
		}
	}
}
