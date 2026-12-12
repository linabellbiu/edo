package deployment

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edo/internal/cache"
	"edo/internal/model"
	"github.com/redis/go-redis/v9"
)

// 只用隔离的宿主机临时目录和本机已缓存的 Redis 镜像，第二个容器必须从同一目录恢复。
func TestRuntimeUsageHostMountIntegration(t *testing.T) {
	if os.Getenv("EDO_TEST_DOCKER_INTEGRATION") != "1" {
		t.Skip("未启用真实 Docker 集成测试")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	invoke := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", args...).Output()
		if err != nil {
			t.Fatalf("临时 Redis 容器操作 %s 失败: %v", args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	image := os.Getenv("EDO_REDIS_IMAGE")
	if image == "" {
		image = "docker.io/library/redis:7.4.9"
	}
	password := rand.Text()
	start := func() (*Service, func()) {
		t.Helper()
		id := invoke("run", "--rm", "--pull", "never", "-d", "--name", "edo-usage-"+strings.ToLower(rand.Text()),
			"--mount", "type=bind,source="+dir+",target=/data", "--publish", "127.0.0.1::6379", "--memory", "96m", "--cpus", "0.5",
			image, "redis-server", "--appendonly", "yes", "--appendfsync", "everysec", "--requirepass", password)
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			cleanup, done := context.WithTimeout(context.Background(), 20*time.Second)
			defer done()
			if err := exec.CommandContext(cleanup, "docker", "stop", id).Run(); err != nil {
				t.Errorf("关闭测试实例失败: %v", err)
				return
			}
			stopped = true
		}
		t.Cleanup(stop)
		addr := invoke("port", id, "6379/tcp")
		if !strings.HasPrefix(addr, "127.0.0.1:") {
			t.Fatal("测试端口没有绑定本机")
		}
		client := redis.NewClient(&redis.Options{Addr: addr, Password: password, MaxRetries: -1})
		t.Cleanup(func() { _ = client.Close() })
		for deadline := time.Now().Add(12 * time.Second); client.Ping(ctx).Err() != nil; {
			if time.Now().After(deadline) {
				t.Fatal("测试实例未就绪")
			}
			time.Sleep(100 * time.Millisecond)
		}
		s := NewService(nil, nil, nil, nil, nil, "", nil)
		s.ConfigureUsageHistory(client, "test:restart")
		return s, stop
	}
	s, stop := start()
	key := "isolated-usage-history"
	now := time.Now().UTC().Add(-40 * time.Second)
	first := model.RuntimeUsageSample{At: now, CPUMillicores: 0.000326, MemoryBytes: 13573703}
	older := model.RuntimeUsageSample{At: now.Add(-12 * time.Hour), CPUMillicores: 123.15, MemoryBytes: 13012597}
	if err := s.usageHistory.write(ctx, key, older, older.At); err != nil {
		t.Fatal(err)
	}
	s.recordUsage(ctx, key, first, "", nil)
	stop()
	aof, err := os.ReadDir(filepath.Join(dir, "appendonlydir"))
	if err != nil || len(aof) == 0 {
		t.Fatal("未在宿主机临时挂载目录找到 AOF 文件")
	}
	restarted, _ := start()
	restarted.recordUsage(ctx, key, model.RuntimeUsageSample{At: time.Now().UTC(), CPUMillicores: 2, MemoryBytes: 2048}, "", nil)
	view := restarted.runtimeUsageWindow(ctx, key, cache.SnapshotOK, 1440, time.Now().UTC())
	if len(view.Samples) != 3 || view.Samples[0] != older || view.Samples[1] != first || view.HistoryPartial {
		t.Fatalf("挂载后历史不一致: %+v", view)
	}
	t.Logf("第二个临时容器从宿主机 AOF 恢复了近期、长期两种精度的样本，共 %d 个点", len(view.Samples))

	// 压缩时间写满一轮，验证真实 Redis 上的字段上限与空间占用。
	h := restarted.usageHistory
	const full = "rotation"
	end := time.Now().UTC().Truncate(usageFineStep)
	for at := end.Add(-time.Duration(usageBucketSlots+1) * usageBucket); !at.After(end); {
		p := model.RuntimeUsageSample{At: at, MemoryBytes: 1024, CPUMillicores: 10}
		if err := h.write(ctx, full, p, at); err != nil {
			t.Fatal(err)
		}
		if at.Before(end.Add(-time.Hour)) {
			at = at.Add(usageBucket)
		} else {
			at = at.Add(usageFineStep)
		}
	}
	for suffix, limit := range map[string]int{":raw": usageFineSlots, ":peaks": usageBucketSlots} {
		name := h.series(full) + suffix
		count, err := h.client.HLen(ctx, name).Result()
		if err != nil || count != int64(limit) {
			t.Fatalf("%s 轮转后有 %d 个字段，预期 %d 个: %v", suffix, count, limit, err)
		}
		size, err := h.client.MemoryUsage(ctx, name).Result()
		if err != nil || size <= 0 {
			t.Fatalf("统计监控存储占用失败: %v", err)
		}
		t.Logf("%s 共 %d 个字段，占用 %d 字节内存", suffix, count, size)
	}
}
