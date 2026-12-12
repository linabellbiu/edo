package deployment

import (
	"context"
	"testing"
	"time"

	"edo/internal/access"
	"edo/internal/cache"
	"edo/internal/kube"
	"edo/internal/model"
)

func TestRuntimeUsageHistory(t *testing.T) {
	service := NewService(nil, nil, nil, nil, nil, "", nil)
	record := &model.DeploymentRecord{ID: "current", ProjectID: "p1", KubernetesUID: "deployment-a"}
	state := &kube.RuntimeState{ObservationScope: "original"}
	key := kubernetesUsageKey(record, state)
	now := time.Now().UTC()
	if view := service.cachedUsage(key, cache.SnapshotOK); view.State != cache.SnapshotPending || len(view.Samples) != 0 {
		t.Fatalf("未同步时不应填充伪造样本: %+v", view)
	}
	for i := 65; i >= 0; i-- {
		at := now.Add(-time.Duration(i) * 15 * time.Second)
		service.saveUsage(key, model.RuntimeUsageSample{At: at, CPUMillicores: float64(i), MemoryBytes: 4096}, at)
	}
	service.saveUsage(key, model.RuntimeUsageSample{At: now, CPUMillicores: 99}, now)
	service.saveUsage(key, model.RuntimeUsageSample{At: now.Add(-time.Second), CPUMillicores: 999}, now)
	view := service.cachedUsage(key, cache.SnapshotOK)
	if view.State != cache.SnapshotOK || len(view.Samples) != 60 || view.Samples[0].CPUMillicores != 59 || view.Samples[59].CPUMillicores != 0 {
		t.Fatalf("时序、去重、真实零值或长度不正确: %+v", view)
	}
	if view := service.cachedUsage(key, cache.SnapshotStale); view.State != cache.SnapshotStale {
		t.Fatal("运行位置已过期时指标也要提示过期")
	}
	service.saveUsage(key, model.RuntimeUsageSample{}, now)
	if view := service.cachedUsage(key, cache.SnapshotOK); view.State != cache.SnapshotStale || len(view.Samples) != 60 {
		t.Fatal("采样失败不应删除有效期内的样本")
	}
	if points, status := service.runtimeUsage.Get(key, now.Add(5*time.Minute)); status.State != cache.SnapshotUnavailable || len(points) != 0 {
		t.Fatal("过期超过保留上限")
	}
	for _, mutation := range []func(*model.DeploymentRecord){
		func(r *model.DeploymentRecord) { r.KubernetesUID = "deployment-b" },
		func(r *model.DeploymentRecord) { r.ProjectID = "p2" },
		func(r *model.DeploymentRecord) { r.ID = "next" },
	} {
		changed := *record
		mutation(&changed)
		if view := service.cachedUsage(kubernetesUsageKey(&changed, state), cache.SnapshotOK); len(view.Samples) > 0 {
			t.Fatal("资源身份改变后复用了旧用量")
		}
	}
	state.ObservationScope = "new-connection"
	if view := service.cachedUsage(kubernetesUsageKey(record, state), cache.SnapshotOK); len(view.Samples) > 0 {
		t.Fatal("新连接复用了旧用量")
	}
	if dockerUsageKey("same", &RuntimeState{usageContainers: []string{"a"}}) == dockerUsageKey("same", &RuntimeState{usageContainers: []string{"b"}}) {
		t.Fatal("重建后的容器不能复用原样本")
	}
}

func TestRuntimeUsageComposeSnapshotAndRevocation(t *testing.T) {
	f := newContainerControlFixture(t)
	configureDeploymentAuthorizationTestActor(t, f.db, f.record.ProjectID, f.record.DepartmentID, "operator", access.PermissionClusterRead)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.service.RunRuntimeSnapshotSync(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		state, _, err := f.service.CachedRuntimeState(f.ctx, f.record.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state != nil && state.Usage != nil && state.Usage.State == cache.SnapshotOK {
			usage := state.Usage.Samples
			if len(usage) != 1 || usage[0].MemoryBytes != 3*1536 || usage[0].CPUMillicores != 30 {
				t.Fatalf("多服务聚合结果不正确: %+v", usage)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("未收到运行中 3 个容器的样本，共请求 %d 次，状态 %+v", f.statsRequests.Load(), state)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := f.db.Create(&model.UserPermission{UserID: "operator", Permission: access.PermissionClusterRead, Effect: model.PermissionDeny}).Error; err != nil {
		t.Fatal(err)
	}
	if state, _, err := f.service.CachedRuntimeState(f.ctx, f.record.ID); err != nil || state == nil || state.Usage != nil {
		t.Fatalf("撤销主机读取权限后不应保留用量: %+v %v", state, err)
	}
	if f.statsRequests.Load() != 3 || f.writes.Load() != 0 {
		t.Fatalf("读取缓存不应再次采样或写入: stats=%d writes=%d", f.statsRequests.Load(), f.writes.Load())
	}
}
