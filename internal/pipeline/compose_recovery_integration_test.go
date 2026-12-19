package pipeline

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/model"
)

// 使用内置发布模板和真正的 Compose 健康检查，整个流程不切换探针，也不改动 .env。
func TestComposeStackUnhealthyUpgradeRecoveryIntegration(t *testing.T) {
	if os.Getenv("EDO_TEST_DOCKER_INTEGRATION") != "1" {
		t.Skip("未启用真实 Docker 集成测试")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("EXPECTED=3.20.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project := "edo-recovery-" + uuid.NewString()
	cfg := model.WorkflowNodeConfig{
		Compose:              &model.ComposeDeploymentSettings{ProjectName: project, TagVariable: "${EDO_IMAGE_TAG}"},
		DeploymentParameters: "--env-file .env",
	}
	const content = `services:
  api:
    image: alpine:3.20
    deploy:
      replicas: 2
    init: true
    command: [sleep, '300']
    env_file: .env
    healthcheck:
      test: [CMD, grep, -Fq, "${EXPECTED}", /etc/alpine-release]
      interval: 2s
      timeout: 1s
      retries: 1
  worker:
    image: alpine:3.22
    init: true
    command: [sleep, '300']
`
	current := filepath.Join(dir, ".edo", "compose", project, "current.yml")
	cmd := func(ctx context.Context, args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, "docker", append([]string{"compose", "--project-directory", dir, "--project-name", project, "--env-file", ".env", "--file", current}, args...)...)
		c.Dir = dir
		return c
	}
	t.Cleanup(func() {
		if _, err := os.Stat(current); os.IsNotExist(err) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if out, err := cmd(ctx, "down").CombinedOutput(); err != nil {
			t.Errorf("清理临时项目失败: %v %s", err, out)
		}
	})
	deploy := func(id, source string) (string, error) {
		t.Helper()
		script, err := composeStackScript(source, cfg, dir, 120, "")
		if err != nil {
			t.Fatal(err)
		}
		c := exec.CommandContext(t.Context(), "sh", "-se")
		c.Dir = dir
		c.Stdin = strings.NewReader(script)
		c.Env = append(os.Environ(), "EDO_DEPLOYMENT_ID="+id, "EDO_DEPLOYMENT_TARGET_ID=target", "EDO_COMMIT_SHA=test")
		data, err := c.CombinedOutput()
		return string(data), err
	}
	verify := func() string {
		t.Helper()
		data, err := cmd(t.Context(), "ps", "--all", "--format", "{{.Service}} {{.Image}} {{.Health}} {{.State}} {{.ID}}").Output()
		if err != nil || strings.Count(string(data), "api alpine:3.20 healthy running ") != 2 ||
			strings.Count(string(data), "worker alpine:3.22  running ") != 1 {
			t.Fatalf("未恢复预期的服务、健康状态或镜像引用: %v %s", err, data)
		}
		worker, err := cmd(t.Context(), "ps", "-q", "worker").Output()
		if err != nil || len(worker) == 0 {
			t.Fatalf("读取 worker 实例失败: %v", err)
		}
		return string(worker)
	}
	if output, err := deploy("first", content); err != nil {
		t.Fatalf("首发失败: %v %s", err, output)
	}
	before := verify()
	output, err := deploy("bad", strings.Replace(content, "alpine:3.20", "alpine:3.22", 1))
	if err == nil || !strings.Contains(output, "unhealthy") || !strings.Contains(output, "已恢复上一镜像配置") {
		t.Fatalf("升级失败或自动恢复未按预期报告: %v %s", err, output)
	}
	if verify() != before {
		t.Error("失败升级重启了未变化的 worker")
	}
	if data, err := os.ReadFile(current); err != nil || string(data) != content+"\n" {
		t.Fatalf("当前配置与上次成功发布快照不一致: %v", err)
	}
}
