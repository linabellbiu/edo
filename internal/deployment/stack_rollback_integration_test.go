package deployment

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/cache"
	"edo/internal/config"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

// TestComposeStackRollbackIntegration 使用本地已存在的两个 Alpine 版本，不拉取或修改镜像。
// Compose 首发和升级用于准备现场，回退从 EDO 预检、确认及执行入口发起，只将 SSH 替换为本机执行。
func TestComposeStackRollbackIntegration(t *testing.T) {
	if os.Getenv("EDO_TEST_DOCKER_INTEGRATION") != "1" {
		t.Skip("未启用真实 Docker 集成测试")
	}
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := "edo-rollback-" + uuid.NewString()
	currentFile := filepath.Join(directory, ".edo", "compose", project, "current.yml")
	s, db, endpoint := newDeploymentTestService(t)
	// Docker stats 需要等待前后两次采样，使用正常运行时的超时配置。
	s.docker = dockerengine.NewService(db, nil, config.Runtime{ConnectTimeout: 10 * time.Second, RequestTimeout: 30 * time.Second})
	ctx, cancel := context.WithTimeout(deploymentExecutionTestContext(), 3*time.Minute)
	defer cancel()
	docker := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "docker", args...)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("调用 Docker %s 失败: %v", args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	host := docker("context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpoint).Update("host", host).Error; err != nil {
		t.Fatal(err)
	}
	runner := &stackHostRunner{t: t, directory: directory, localDocker: true}
	s.ssh = runner
	digest := func(image string) string {
		t.Helper()
		ref := docker("image", "inspect", "--format", "{{index .RepoDigests 0}}", image)
		if !immutableImageReference(ref) {
			t.Fatalf("%s 缺少本地镜像摘要", image)
		}
		return ref
	}
	prior, current := digest("alpine:3.20"), digest("alpine:3.22")
	if prior == current {
		t.Fatal("升级镜像必须与原版本不同")
	}
	// 这些容器只执行 sleep，复用 Docker 默认网桥，避免临时项目额外分配宿主机子网。
	content := func(image string) string {
		return fmt.Sprintf(`services:
  api:
    image: %s
    network_mode: bridge
    init: true
    command: [sleep, '300']
  cache:
    image: %s
    network_mode: bridge
    init: true
    command: [sleep, '300']`, image, prior)
	}
	release := stackRollbackHistory(t, db, directory, project, current, content)
	scope := dockerengine.ComposeProjectScope{HostID: dockerTestHostID, ProjectName: project, WorkingDirectory: directory, Services: []string{"api", "cache"}}
	compose := []string{"compose", "--env-file", "/dev/null", "--project-name", project, "--project-directory", directory, "--file", currentFile}
	before := release(prior)
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		if data, err := exec.CommandContext(cleanup, "docker", append(compose, "down")...).CombinedOutput(); err != nil {
			t.Errorf("清理临时项目 %s 失败: %v %s", project, err, data)
		}
	})
	up := func() {
		t.Helper()
		docker(append(compose, "up", "-d", "--no-build", "--pull", "never", "--scale", "api=2", "--wait")...)
	}
	verify := func(image string) string {
		t.Helper()
		state, ids, err := s.docker.ComposeRollbackImages(ctx, endpoint, scope, []string{image, prior})
		if err != nil || !state.Running || state.Count != 3 || len(state.Services) != 2 || len(state.Services[0].Containers) != 2 || len(state.Services[1].Containers) != 1 {
			t.Fatalf("未确认 API 两个副本和缓存实例均在运行: %v", err)
		}
		for _, item := range state.Services[0].Containers {
			if !item.Running || item.Image != image || item.ImageID != ids[image] {
				t.Fatalf("API 镜像身份或运行状态不符 %s %s", item.Image, item.ImageID)
			}
		}
		cache := state.Services[1].Containers[0]
		if !cache.Running || cache.Image != prior || cache.ImageID != ids[prior] || cache.StartedAt == nil {
			t.Fatal("缓存服务状态或镜像不符")
		}
		return cache.ID + cache.StartedAt.String()
	}
	up()
	cacheBefore := verify(prior)
	source := release(current)
	up()
	if verify(current) != cacheBefore {
		t.Fatal("升级重启或替换了未变化的服务")
	}
	// 使用与后台相同的实例核验和采样路径，确认两个副本与缓存都计入趋势。
	state, err := s.readRuntimeState(ctx, &source)
	if err != nil || state == nil || len(state.usageContainers) != 3 {
		t.Fatalf("未能确定要采样的三个容器: %v", err)
	}
	key, err := s.runtimeSnapshotKey(ctx, &source)
	if err != nil {
		t.Fatal(err)
	}
	if _, published := s.publishRuntimeSample(key, nil, state); !published {
		t.Fatal("未能发布首次采样的运行快照")
	}
	for range 2 {
		s.collectDockerUsage(ctx, &source, key, state)
	}
	usage := s.cachedUsage(dockerUsageKey(key, state), cache.SnapshotOK, DefaultRuntimeUsageMinutes, time.Now().UTC())
	if usage.State != cache.SnapshotOK || len(usage.Samples) != 2 || !usage.Samples[1].At.After(usage.Samples[0].At) {
		t.Fatalf("两次采样没有形成有效趋势: %+v", usage)
	}
	for _, sample := range usage.Samples {
		if sample.MemoryBytes == 0 || sample.CPUMillicores < 0 {
			t.Fatalf("多服务用量不合理: %+v", sample)
		}
		t.Logf("实测 3 个容器合计 CPU %.3fm，内存 %d 字节", sample.CPUMillicores, sample.MemoryBytes)
	}
	preview, err := s.RollbackPreview(ctx, source.ID)
	if err != nil || !preview.CanRollback || preview.StackPreviousID != before.ID || len(preview.StackChanges) != 1 ||
		preview.StackChanges[0] != (StackImageChange{Service: "api", Current: current, Target: prior, Replicas: 2}) {
		t.Fatalf("真实回退预检结果错误: %+v %v", preview, err)
	}
	attempt, err := s.RollbackChecked(ctx, source.ID, "operator", RollbackConfirmation{ExpectedSourceUpdatedAt: preview.SourceUpdatedAt, ExpectedStackFingerprint: preview.StackFingerprint})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(ctx, attempt.ID); err != nil || runner.calls != 1 || runner.code != 0 {
		t.Fatalf("真实回退失败，退出码 %d，错误 %v", runner.code, err)
	}
	if verify(prior) != cacheBefore {
		t.Fatal("回退影响了未发生变化的服务")
	}
	if currentYAML, err := os.ReadFile(currentFile); err != nil || string(currentYAML) != content(prior)+"\n" {
		t.Fatalf("回退后当前快照不符 %v", err)
	}
	var saved model.DeploymentRecord
	if err := db.First(&saved, "uuid = ?", attempt.ID).Error; err != nil || saved.Status != model.DeploymentSucceeded || saved.RollbackSourceID != source.ID {
		t.Fatalf("回退历史不匹配 %v", err)
	}
}
