package dockerengine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"edo/internal/config"
)

func TestBuilderCachePruneArgumentsKeepByAgeAndSize(t *testing.T) {
	got := builderCachePruneArguments(BuilderStorageConfig{Keep: 7 * 24 * time.Hour, MaxBytes: 5 * 1024 * 1024 * 1024})
	want := []string{"buildx", "prune", "--force", "--filter", "until=168h", "--keep-storage", "5368709120"}
	if !slices.Equal(got, want) {
		t.Fatalf("默认回收参数错误：%v", got)
	}
	// 未配置保留量时不过滤，仍只删除未使用的构建缓存。
	if plain := builderCachePruneArguments(BuilderStorageConfig{}); !slices.Equal(plain, []string{"buildx", "prune", "--force"}) {
		t.Fatalf("未配置保留量时不应附加过滤条件：%v", plain)
	}
	// CLI 只接受整小时，不足一小时向上取整，不能退化成删除全部缓存。
	if short := builderCachePruneArguments(BuilderStorageConfig{Keep: 90 * time.Minute}); !slices.Contains(short, "until=2h") {
		t.Fatalf("不足整小时的保留期应向上取整：%v", short)
	}
	// 清理镜像只删除悬空层，正在使用的镜像和容器不受影响。
	if dangling := danglingImagePruneArguments(); !slices.Equal(dangling, []string{"image", "prune", "--force"}) {
		t.Fatalf("悬空镜像清理参数错误：%v", dangling)
	}
}

func TestBuilderMaintenanceWaitsForIdleBuilder(t *testing.T) {
	service := NewService(nil, nil, config.Runtime{DockerBuilderHost: "tcp://builder:2376"})
	now := time.Now()
	if !service.builderIdle(now) {
		t.Fatal("还没有构建记录时不应阻止回收")
	}
	service.beginBuilderBuild()
	if service.builderIdle(now) {
		t.Fatal("构建进行中不得回收存储")
	}
	service.endBuilderBuild()
	if service.builderIdle(now) {
		t.Fatal("刚结束的构建需要留出余量再回收")
	}
	if !service.builderIdle(now.Add(builderMaintenanceIdle + time.Minute)) {
		t.Fatal("空闲超过保留余量后应恢复回收")
	}
}

func TestTruncateBuilderOutputKeepsTail(t *testing.T) {
	output := truncateBuilderOutput(strings.Repeat("镜像层已删除\n", 1000))
	if !strings.HasPrefix(output, "…") || len([]rune(output)) != builderMaintenanceOutput+1 {
		t.Fatalf("回收输出必须有界并保留结尾：长度 %d", len([]rune(output)))
	}
	if short := truncateBuilderOutput("  Total: 1.2GB \n"); short != "Total: 1.2GB" {
		t.Fatalf("短输出应去掉首尾空白：%q", short)
	}
}
