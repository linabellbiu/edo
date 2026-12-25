package dockerengine

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"edo/internal/config"
	"edo/internal/model"
	"edo/internal/testutil"
)

// 仅在独立 Docker 引擎执行。两个镜像都能持续运行，同一个探针只在旧版本上通过。
type recoveryImages struct {
	engine                       *Service
	api                          *client.Client
	target                       string
	oldRef, oldID, newRef, newID string
}

func healthRecoveryImages(t *testing.T) recoveryImages {
	t.Helper()
	if os.Getenv("EDO_TEST_DOCKER_INTEGRATION") != "1" {
		t.Skip("未启用真实 Docker 集成测试")
	}
	engine := NewService(testutil.NewDatabase(t), nil, config.Runtime{ConnectTimeout: 10 * time.Second, RequestTimeout: 30 * time.Second})
	api, err := engine.BuilderClient()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = api.Close() })
	id := "edo-health-" + uuid.NewString()
	tag := func(version string) (string, string) {
		image, err := api.ImageInspect(t.Context(), "alpine:"+version)
		if err != nil {
			t.Fatalf("请预先准备 alpine:%s: %v", version, err)
		}
		ref := "edo.local/" + id + ":" + version
		if _, err := api.ImageTag(t.Context(), client.ImageTagOptions{Source: image.ID, Target: ref}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := api.ImageRemove(ctx, ref, client.ImageRemoveOptions{}); err != nil {
				t.Errorf("清理临时镜像标签失败: %v", err)
			}
		})
		return ref, image.ID
	}
	f := recoveryImages{engine: engine, api: api, target: id}
	f.oldRef, f.oldID = tag("3.20")
	f.newRef, f.newID = tag("3.22")
	return f
}

func (f recoveryImages) verify(t *testing.T, name, label string) string {
	t.Helper()
	result, err := f.api.ContainerInspect(t.Context(), name, client.ContainerInspectOptions{})
	c := result.Container
	if err != nil || c.State == nil || !c.State.Running || c.State.Health == nil || c.State.Health.Status != container.Healthy ||
		c.Image != f.oldID || c.Config == nil || c.Config.Labels[label] != f.target+"-v1" {
		t.Fatalf("运行实例的镜像、健康状态或发布身份未恢复: %v", err)
	}
	return c.ID
}

func (f recoveryImages) cleanupContainer(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), directContainerCleanupTimeout)
		defer cancel()
		api, err := f.engine.builderExecutionClient()
		if err != nil {
			t.Fatal(err)
		}
		defer api.Close()
		if _, err := api.ContainerRemove(ctx, f.target, client.ContainerRemoveOptions{Force: true}); err != nil {
			t.Errorf("清理临时容器失败: %v", err)
		}
	})
}

func TestDockerUnhealthyUpgradeRecoveryIntegration(t *testing.T) {
	f := healthRecoveryImages(t)
	f.cleanupContainer(t)
	deploy := func(ref, imageID, version string) (ImageSnapshot, error) {
		t.Helper()
		cfg := model.DockerContainerConfig{
			Command:     []string{"sleep", "300"},
			HealthCheck: model.DockerHealthCheck{Enabled: true, Command: []string{"grep", "-Fq", "3.20.", "/etc/alpine-release"}, IntervalSeconds: 2, TimeoutSeconds: 1, Retries: 1},
		}
		// 覆盖停止请求超时后等待退出、启动新容器和实际健康检查的整个周期。
		state, warning, err := f.engine.DeployPreparedContainer(t.Context(), LocalEndpointID, f.target, f.target, ref, ref, imageID, f.target+version, 3*time.Minute, cfg, RegistryAuth{}, io.Discard, io.Discard)
		if warning != nil {
			t.Fatal(warning)
		}
		return state, err
	}
	if _, err := deploy(f.oldRef, f.oldID, "-v1"); err != nil {
		t.Fatal(err)
	}
	before := f.verify(t, f.target, "edo.deployment.id")
	if state, err := deploy(f.newRef, f.newID, "-v2"); !errors.Is(err, ErrContainerUnhealthy) || state.PreviousID != f.oldID || state.CurrentID != "" {
		t.Fatalf("升级未按健康检查失败处理: %+v %v", state, err)
	}
	if f.verify(t, f.target, "edo.deployment.id") != before {
		t.Fatal("未恢复原容器")
	}
}

func TestComposeUnhealthyUpgradeRecoveryIntegration(t *testing.T) {
	f := healthRecoveryImages(t)
	project := composeProjectName(f.target)
	const manifest = `services:
  app:
    image: ${EDO_IMAGE}
    command: [sleep, '300']
    healthcheck:
      test: [CMD, grep, -Fq, '3.20.', /etc/alpine-release]
      interval: 2s
      timeout: 1s
      retries: 1
`
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", "compose", "--project-name", project, "--file", "-", "down")
		cmd.Env = append(os.Environ(), "EDO_IMAGE="+f.oldRef)
		cmd.Stdin = strings.NewReader(manifest)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("清理临时 Compose 服务失败: %v %s", err, data)
		}
	})
	deploy := func(ref, imageID, version string) (string, error) {
		return f.engine.DeployCompose(t.Context(), ComposeDeployInput{
			EndpointID: LocalEndpointID, TargetID: f.target, ServiceName: "app", YAML: manifest,
			Image: ref, ExpectedImageID: imageID, DeploymentID: f.target + version, Timeout: time.Minute,
		})
	}
	verify := func() {
		t.Helper()
		items, err := composeServiceContainers(t.Context(), f.api, project, "app")
		if err != nil || len(items) != 1 {
			t.Fatalf("临时项目预期一个实例，实际 %d: %v", len(items), err)
		}
		f.verify(t, items[0].ID, composeReleaseLabel)
	}
	if _, err := deploy(f.oldRef, f.oldID, "-v1"); err != nil {
		t.Fatal(err)
	}
	verify()
	if previous, err := deploy(f.newRef, f.newID, "-v2"); !errors.Is(err, ErrContainerUnhealthy) || previous != f.oldID {
		t.Fatalf("升级未按健康检查失败处理: %s %v", previous, err)
	}
	verify()
}
