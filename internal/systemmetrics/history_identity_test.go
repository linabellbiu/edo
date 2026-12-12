package systemmetrics

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryIdentityKeepsNativeHostAndListener(t *testing.T) {
	s, _ := testHistoryService(t)
	directory := t.TempDir()
	t.Setenv("EDO_CONTAINER_DATA_DIRECTORY", directory)
	t.Setenv("EDO_SYSTEM_METRICS_PROJECT", "")
	for _, host := range []string{"node-a", "node-b"} {
		for _, address := range []string{":8080", ":18080"} {
			digest := sha256.Sum256([]byte(host + "\x00" + address))
			id, file := s.historyIdentity(host, address)
			if file != nil || id != fmt.Sprintf("%x", digest[:12]) {
				t.Fatal("原生进程的主机及监听地址身份不应改变")
			}
		}
	}
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
		t.Fatal("未启用 Compose 监控身份时不应写入目录", err)
	}
}

func TestHistoryComposeIdentityReusesMountedDataWithoutMixingReplicas(t *testing.T) {
	s, _ := testHistoryService(t)
	directory := t.TempDir()
	t.Setenv("EDO_CONTAINER_DATA_DIRECTORY", directory)
	t.Setenv("EDO_SYSTEM_METRICS_PROJECT", "test-a")
	const listener = ":8080"
	first, lease := s.historyIdentity("container-before", listener)
	if lease == nil {
		t.Fatal("没有取得数据目录的持久监控身份")
	}
	if info, err := lease.Stat(); err != nil || info.Mode().Perm() != 0600 || !info.Mode().IsRegular() {
		t.Fatal("标识文件应为当前用户所有的私有普通文件", err)
	}
	replica, otherLease := s.historyIdentity("another-replica", listener)
	if replica == first || otherLease != nil {
		t.Fatal("共享同一目录的并发副本不应串用主实例历史")
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	next, lease := s.historyIdentity("container-after", listener)
	if lease == nil || next != first {
		t.Fatal("容器主机名变化后未沿用已挂载数据中的身份")
	}
	defer lease.Close()
	for _, target := range []struct{ project, directory, addr string }{
		{"test-a", directory, ":18080"},
		{"test-b", directory, listener},
		{"test-a", t.TempDir(), listener},
	} {
		t.Setenv("EDO_SYSTEM_METRICS_PROJECT", target.project)
		t.Setenv("EDO_CONTAINER_DATA_DIRECTORY", target.directory)
		id, file := s.historyIdentity("container-after", target.addr)
		if id == first || file == nil {
			t.Fatal("不同监听地址、项目或数据目录不应共用同一节点")
		}
		_ = file.Close()
	}
}

func TestHistoryComposeIdentitySurvivesCollectorRestart(t *testing.T) {
	s, _ := testHistoryService(t)
	t.Setenv("EDO_CONTAINER_DATA_DIRECTORY", t.TempDir())
	t.Setenv("EDO_SYSTEM_METRICS_PROJECT", "test-recreate")
	client := s.history.client
	s.ConfigureHistory(client, "test:compose", ":8080")
	if s.history.identity == nil {
		t.Fatal("未启用持久监控身份")
	}
	now := time.Now().UTC()
	if err := s.history.append(t.Context(), Snapshot{CollectedAt: now}); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	restarted := &Service{logger: s.logger}
	restarted.ConfigureHistory(client, "test:compose", ":8080")
	if restarted.history.identity == nil || restarted.history.nodeID != s.history.nodeID ||
		restarted.history.cleanup.registration == s.history.cleanup.registration {
		t.Fatal("采集结束后应释放节点身份，重启后复用原节点并独立注册清理任务")
	}
	defer restarted.history.identity.Close()
	view, err := restarted.historyAt(t.Context(), 7*24*time.Hour, 0, now)
	if err != nil || len(view.Points) != 1 || !view.Points[0].CollectedAt.Equal(now) {
		t.Fatal("持久化历史未在重启后恢复", err)
	}
}

func TestHistoryComposeIdentityDoesNotFollowLinksOrReplaceDamagedFiles(t *testing.T) {
	s, _ := testHistoryService(t)
	directory := t.TempDir()
	t.Setenv("EDO_CONTAINER_DATA_DIRECTORY", directory)
	t.Setenv("EDO_SYSTEM_METRICS_PROJECT", "test-a")
	path := filepath.Join(directory, ".system-metrics-"+historyNodeID("test-a", ":8080")+".id")
	target := filepath.Join(directory, "unrelated")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if id, file := s.historyIdentity("container", ":8080"); file != nil || id == "" {
		t.Fatal("异常路径应退回独立的容器身份")
	}
	if info, err := os.Stat(target); err != nil || info.Size() != 0 {
		t.Fatal("不应沿符号链接修改其他文件", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, file := s.historyIdentity("container", ":8080"); file != nil {
		t.Fatal("不应接受异常的监控标识文件")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "invalid" {
		t.Fatal("不得覆盖已有异常标识文件", err)
	}
}
