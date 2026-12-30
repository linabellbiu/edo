package kube

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"edo/internal/config"
	"edo/internal/model"
	"edo/internal/secret"
)

func TestConnectionRetryPausesQueuedWorkAndReusesVersion(t *testing.T) {
	f := newRBACFixture(t)
	s := f.service
	s.ConfigureInventoryMonitoring()
	testNodeMonitor(t, s)
	var calls atomic.Int32
	server := connectionStatusTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/version" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"gitVersion":"v1.35.5"}`)
	})
	setConnectionStatusServer(t, f, server)
	ctx := t.Context()
	cluster, err := s.Find(ctx, f.cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ready, err := s.MonitoredVersion(ctx, cluster.ID); ready || err != nil {
		t.Fatalf("首次探测前应保留主机状态: %v %v", ready, err)
	}
	s.refreshConnectionMonitoring(ctx)
	checked := waitForCachedConnection(t, f, f.adminCtx, "connected")
	actor := &clusterAuthorization{Enforced: true, CacheKey: "member", Version: "v1"}
	if got := s.readCachedConnectionStatus(cluster, actor); got.Status != "unknown" {
		t.Fatalf("基础探测成功不能作为成员的授权结果: %+v", got)
	}
	for range 5 {
		if got, ready, err := s.MonitoredVersion(ctx, cluster.ID); err != nil || !ready || got != "v1.35.5" {
			t.Fatalf("主机巡检未复用探测结果: %q %v %v", got, ready, err)
		}
	}
	version := clusterQueryVersion(cluster)
	cache := s.connections
	cache.recordTransportFailure(version, checked.CheckedAt.Add(-time.Second), syscall.ECONNREFUSED)
	for _, err := range []error{ErrResourceForbidden, context.Canceled, context.DeadlineExceeded, ErrResourceNotFound} {
		cache.recordTransportFailure(version, time.Now(), err)
	}
	if cache.backgroundPaused(version) {
		t.Fatal("旧请求和资源级错误不能阻塞集群采集")
	}
	def, _ := ResourceType("nodes")
	target := inventoryTarget{cluster: cluster, def: def, key: inventoryKey(cluster.ID, version, def, "")}
	last := &inventoryCollection{at: time.Now()}
	s.inventory.store(target.key, def, last, nil)
	for range 10 {
		cache.recordTransportFailure(version, time.Now(), syscall.ECONNREFUSED)
	}
	failed := waitForCachedConnection(t, f, f.adminCtx, "unreachable")
	if got := s.readCachedConnectionStatus(cluster, actor); got.Status != "unreachable" {
		t.Fatalf("身份探测暂停时仍应显示基础连接失联: %+v", got)
	}
	if got := failed.ExpiresAt.Sub(*failed.CheckedAt); got != 10*time.Second {
		t.Fatalf("并发失败不应重复计数: %v", got)
	}
	if _, _, err := s.MonitoredVersion(ctx, cluster.ID); !errors.Is(err, ErrClusterUnreachable) {
		t.Fatalf("主机应感知集群失联: %v", err)
	}
	s.fetchInventory(ctx, target)
	s.collectNodeMonitoring(ctx)
	active := map[inventoryCollectionKey]bool{}
	s.scheduleInventory(ctx, make(chan inventoryCollectionKey, inventoryConcurrent), active)
	if len(active) != 0 || calls.Load() != 1 {
		t.Fatalf("失联后仍有后台请求: active=%d calls=%d", len(active), calls.Load())
	}
	query, err := s.clusterQueries(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	read := WithInventoryRead(ctx)
	collection, err := s.inventory.collection(read, query, def, "")
	_, stale := InventoryReadStatus(read)
	if err != nil || collection != last || !stale {
		t.Fatalf("失联时应保留旧快照并标记过期: %v %v", err, stale)
	}
	other := *cluster
	other.ID = "other"
	rotated := *cluster
	rotated.KubeconfigCiphertext += "rotated"
	if cache.backgroundPaused(clusterQueryVersion(&other)) || cache.backgroundPaused(clusterQueryVersion(&rotated)) {
		t.Fatal("退避跨越了集群或连接版本")
	}
	if _, err := s.Ping(ctx, cluster.ID); err != nil || calls.Load() != 2 {
		t.Fatalf("显式测试仍须现场核验: calls=%d err=%v", calls.Load(), err)
	}
	cache.mu.Lock()
	cache.monitorEntries[connectionStatusKey(cluster, nil)].value.ExpiresAt = new(time.Now().Add(-time.Second))
	cache.mu.Unlock()
	s.refreshConnectionMonitoring(ctx)
	waitForCachedConnection(t, f, f.adminCtx, "connected")
	if cache.backgroundPaused(version) || calls.Load() != 3 {
		t.Fatalf("下一轮应由一次基础检查恢复所有后台任务: %d", calls.Load())
	}
}

func newConnectionRetryTarget(t *testing.T, handler http.HandlerFunc) (*Service, *model.KubernetesCluster) {
	t.Helper()
	server := connectionStatusTestServer(t, handler)
	manager, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	cluster := &model.KubernetesCluster{ID: "retry-monitor", IsActive: true, Mode: model.KubernetesKubeconfig, APIServer: server.URL}
	cluster.KubeconfigCiphertext, err = manager.Encrypt(kubeconfigForServer(server), kubeconfigAAD(cluster.ID))
	if err != nil {
		t.Fatal(err)
	}
	return NewService(nil, manager, config.Runtime{RequestTimeout: connectionCheckTimeout}), cluster
}

func TestConnectionRetryMonitorManualRecovery(t *testing.T) {
	var calls atomic.Int32
	var healthy atomic.Bool
	s, cluster := newConnectionRetryTarget(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"gitVersion":"v1.35.5"}`)
	})
	ctx := t.Context()
	cache := s.connections
	key := connectionStatusKey(cluster, nil)
	var events atomic.Int32
	s.ConfigureRealtime(rbacEvents(func(_ context.Context, resource, id string) {
		if resource == "clusters" && id == cluster.ID {
			events.Add(1)
		}
	}))
	probe := func(refresh bool, want string) ConnectionStatus {
		t.Helper()
		s.cachedConnectionStatus(ctx, cluster, nil, refresh)
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			value := s.readCachedConnectionStatus(cluster, nil)
			if !value.Checking {
				if value.Status != want || value.CheckedAt == nil || value.ExpiresAt == nil {
					t.Fatalf("期望探测结果 %s，实际为 %+v", want, value)
				}
				return value
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("等待集群连接检查超时")
		return ConnectionStatus{}
	}

	version := clusterQueryVersion(cluster)
	// 只移动已完成探测的过期时间，保留实际请求与每轮探测计数。
	delays := [...]int{10, 10, 10, 30, 30, 30, 60, 60, 60, 60, 300, 300}
	for i, seconds := range delays {
		if i > 0 {
			cache.mu.Lock()
			cache.monitorEntries[key].value.ExpiresAt = new(time.Now().Add(-time.Second))
			cache.mu.Unlock()
			if !cache.backgroundPaused(version) {
				t.Fatal("探测到期时应继续暂停其他采集，等待基础连接确认恢复")
			}
		}
		failed := probe(false, "unreachable")
		if got := failed.ExpiresAt.Sub(*failed.CheckedAt); got != time.Duration(seconds)*time.Second || calls.Load() != int32(i+1) {
			t.Fatalf("第 %d 轮探测应等待 %d 秒，实际 %v，共请求 %d 次", i+1, seconds, got, calls.Load())
		}
	}
	if events.Load() != 1 {
		t.Fatalf("状态不变的巡检不应重复推送，实际收到 %d 次", events.Load())
	}
	healthy.Store(true)
	for range 5 {
		if status := s.cachedConnectionStatus(ctx, cluster, nil, false); status.Checking || status.Status != "unreachable" {
			t.Fatalf("退避期内后台探测应复用上次结果: %+v", status)
		}
	}
	if got := calls.Load(); got != int32(len(delays)) {
		t.Fatalf("退避期内发出了额外请求，共 %d 次", got)
	}

	// 越过手动刷新的合并窗口，保留尚未到期的后台检查时间。
	cache.mu.Lock()
	cache.monitorEntries[key].value.CheckedAt = new(time.Now().Add(-3 * time.Second))
	cache.mu.Unlock()
	recovered := probe(true, "connected")
	if got := calls.Load(); got != int32(len(delays)+1) || recovered.ExpiresAt.Sub(*recovered.CheckedAt) != connectionStatusTTL || cache.backgroundPaused(version) {
		t.Fatalf("手动刷新应探测一次并恢复正常间隔，实际请求 %d 次，状态 %+v", got, recovered)
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if entry := cache.monitorEntries[key]; entry.failures != 0 || entry.gitVersion != "v1.35.5" {
		t.Fatalf("手动刷新后应重置失败计数并更新集群版本，实际为 %d、%q", entry.failures, entry.gitVersion)
	}
}

func TestConnectionRetryMonitorDoesNotReplayRetryAfter(t *testing.T) {
	var calls atomic.Int32
	s, cluster := newConnectionRetryTarget(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"gitVersion":"v1.35.5"}`)
	})
	status, _ := s.checkConnection(t.Context(), cluster, nil)
	if got := calls.Load(); got != 1 || status.Status != "unreachable" {
		t.Fatalf("集群限流后本轮不能隐式重试，实际请求 %d 次，状态 %+v", got, status)
	}
}
