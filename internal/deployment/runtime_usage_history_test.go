package deployment

import (
	"edo/internal/cache"
	"edo/internal/model"
	"edo/internal/monitoringrange"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"math"
	"strings"
	"testing"
	"time"
)

func testUsageStore(t *testing.T) (*miniredis.Miniredis, *Service) {
	t.Helper()
	db := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: db.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	s := NewService(nil, nil, nil, nil, nil, "", nil)
	s.ConfigureUsageHistory(client, "test:usage")
	return db, s
}

func TestUsageHistoryPeakSamplesAndRetention(t *testing.T) {
	db, s := testUsageStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(usageBucket).Add(3 * time.Minute)
	key := "project-A\x00private-workload"
	h := s.usageHistory
	old := now.Add(-3 * time.Hour)
	pts := []model.RuntimeUsageSample{
		{At: old, CPUMillicores: 0.013, MemoryBytes: math.MaxUint64 - 4},
		{At: old.Add(20 * time.Second), CPUMillicores: 93.7, MemoryBytes: 4},
		{At: old.Add(40 * time.Second), CPUMillicores: 0.02, MemoryBytes: math.MaxUint64 - 2},
		{At: old.Add(60 * time.Second), CPUMillicores: 1.0, MemoryBytes: 9},
	}
	for _, p := range pts {
		if err := h.write(ctx, key, p, p.At); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.write(ctx, key, pts[0], old); err != nil {
		t.Fatal(err)
	}
	got, err := h.read(ctx, key, old, now, true)
	if err != nil || len(got) != 2 || got[0] != pts[1] || got[1] != pts[2] {
		t.Fatalf("峰值必须使用各自的真实时间及原始读数: %+v %v", got, err)
	}
	fine, err := h.read(ctx, key, old, old.Add(time.Hour), false)
	if err != nil || len(fine) != 4 || fine[2] != pts[2] {
		t.Fatalf("细粒度采样或相同时间去重错误: %+v %v", fine, err)
	}
	for _, k := range db.Keys() {
		if strings.Contains(k, "private-workload") || db.TTL(k) > monitoringrange.Retention || db.TTL(k) <= 0 {
			t.Fatal("历史键应只包含身份摘要且有界过期")
		}
	}
	db.FastForward(time.Hour)
	if db.Exists(h.series(key)+":raw") || !db.Exists(h.series(key)+":peaks") {
		t.Fatal("细粒度与长期历史未分别轮转")
	}
	db.FastForward(71 * time.Hour)
	if len(db.Keys()) != 0 {
		t.Fatal("已无采样的实例应自动物理清理")
	}
}

func TestUsageHistoryLongWindowBoundariesAndRotation(t *testing.T) {
	db, s := testUsageStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(usageBucket)
	const key = "current"
	h := s.usageHistory
	// 将时间推进超过一圈。即使物理清理滞后，不能读到 72 小时以外的点。
	for i := usageBucketSlots + 10; i > 0; i-- {
		at := now.Add(-time.Duration(i) * usageBucket)
		if err := h.write(ctx, key, model.RuntimeUsageSample{At: at, CPUMillicores: float64(i), MemoryBytes: uint64(i)}, at); err != nil {
			t.Fatal(err)
		}
	}
	for suffix, maxCount := range map[string]int64{":raw": int64(usageFineSlots), ":peaks": int64(usageBucketSlots)} {
		if n := h.client.HLen(ctx, h.series(key)+suffix).Val(); n <= 0 || n > maxCount {
			t.Fatalf("轮转超出最大条数 %s: %d", suffix, n)
		}
	}
	current := model.RuntimeUsageSample{At: now, MemoryBytes: 1024}
	s.saveUsage(key, current, now)
	for _, m := range []int{180, 360, 720, 1440, 4320, 10080} {
		view := s.runtimeUsageWindow(ctx, key, cache.SnapshotOK, m, now)
		if view.State != cache.SnapshotOK || view.To.Sub(view.From) != time.Duration(m)*time.Minute || view.HistoryPartial ||
			view.HistoryBefore == nil || !view.HistoryBefore.Equal(now) || len(view.Samples) < 2 || len(view.Samples) > 580 || view.Samples[len(view.Samples)-1] != current {
			t.Fatalf("窗口 %d 数据或开销不符合预期: %d", m, len(view.Samples))
		}
		last := now.Add(-monitoringrange.Retention)
		for _, p := range view.Samples {
			if !p.At.After(last) || p.At.Before(view.From) || p.At.After(now) {
				t.Fatalf("窗口 %d 读到越界时间 %v", m, p.At)
			}
			last = p.At
		}
	}
	if s.runtimeUsageWindow(ctx, "other", cache.SnapshotOK, 10080, now).State != cache.SnapshotPending {
		t.Fatal("不应为其他实例返回历史")
	}
	if got := s.runtimeUsageWindow(ctx, key, cache.SnapshotOK, 15, now); len(got.Samples) != 1 || got.HistoryBefore != nil {
		t.Fatal("默认列表读取了长期历史")
	}
	db.Close()
	failed := s.runtimeUsageWindow(ctx, key, cache.SnapshotOK, 1440, now)
	if !failed.HistoryPartial || len(failed.Samples) != 1 || failed.Samples[0] != current {
		t.Fatal("历史读取失败后应明确标记且保留当前读数")
	}
}

func TestUsageHistoryKubernetesRestart(t *testing.T) {
	_, s := testUsageStore(t)
	now := time.Now().UTC().Add(-time.Second)
	key := "project-a\x00cluster-a\x00deployment-uid"
	first := model.RuntimeUsageSample{At: now.Add(-10 * time.Minute), CPUMillicores: 20, MemoryBytes: 50}
	if err := s.usageHistory.write(t.Context(), key, first, first.At); err != nil {
		t.Fatal(err)
	}
	restarted := NewService(nil, nil, nil, nil, nil, "", nil)
	restarted.ConfigureUsageHistory(s.usageHistory.client, "test:usage")
	restarted.recordUsage(t.Context(), key, model.RuntimeUsageSample{At: now, CPUMillicores: 7, MemoryBytes: 100}, "", nil)
	got := restarted.runtimeUsageWindow(t.Context(), key, cache.SnapshotOK, 15, now)
	if len(got.Samples) != 2 || got.Samples[0] != first || got.Samples[1].MemoryBytes != 100 {
		t.Fatalf("重启后未恢复原有采样 %+v", got)
	}
}
