package dockerengine

import (
	"bytes"
	"errors"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"edo/internal/model"
)

// 只在独立引擎运行。首次部署不能执行更新命令，二次部署先停旧容器，再沿用原启动参数。
func TestDockerUpdateCommandIntegration(t *testing.T) {
	f := healthRecoveryImages(t)
	target, app, release := uuid.NewString(), uuid.NewString(), uuid.NewString()
	record := model.DeploymentRecord{
		ID: release, ApplicationID: app, ProjectID: uuid.NewString(), TargetID: target, WorkloadName: f.target,
		HostID: model.BuiltinLocalHostID, RuntimeID: LocalEndpointID, Platform: model.DeploymentDocker,
		DeploymentPlanKind: model.DeploymentPlanDocker, Status: model.DeploymentSucceeded, ExpectedImageID: f.oldID,
	}
	f.cleanupContainer(t)
	cfg := model.DockerContainerConfig{Command: []string{"sleep", "900"}, UpdateScript: `docker stop --timeout 2 "${EDO_CONTAINER_ID}"`}
	var output bytes.Buffer
	deploy := func(id, ref, imageID string) (ImageSnapshot, error) {
		t.Helper()
		output.Reset()
		state, warning, err := f.engine.DeployPreparedContainer(WithContainerDeployment(t.Context(), &record),
			LocalEndpointID, target, f.target, ref, ref, imageID, id, 4*time.Minute, cfg, RegistryAuth{}, &output, io.Discard)
		if warning != nil {
			t.Fatal(warning)
		}
		return state, err
	}
	if _, err := deploy(release, f.oldRef, f.oldID); err != nil || strings.Contains(output.String(), "自定义更新命令") {
		t.Fatalf("首次部署未跳过更新命令: %v %s", err, output.String())
	}
	if err := f.engine.db.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	before := f.verifyRunningContainer(t, f.oldID, release)
	next := uuid.NewString()
	record.ApplicationID = uuid.NewString()
	if _, err := deploy(next, f.newRef, f.newID); !errors.Is(err, ErrContainerOwnershipConflict) {
		t.Fatalf("不应接管其他应用: %v", err)
	}
	record.ApplicationID = app
	cfg.UpdateScript = `docker inspect --format '{{.NoSuchField}}' "${EDO_CONTAINER_NAME}"`
	if _, err := deploy(next, f.newRef, f.newID); !errors.Is(err, ErrContainerUpdateCommandFailed) || f.verifyRunningContainer(t, f.oldID, release) != before {
		t.Fatalf("更新前命令失败时应保留原容器: %v", err)
	}
	cfg.UpdateScript = `docker stop --timeout 2 "${EDO_CONTAINER_NAME}"`
	state, err := deploy(next, f.newRef, f.newID)
	if err != nil || state.CurrentID != f.newID || state.PreviousID != f.oldID ||
		!strings.Contains(output.String(), "旧容器已停止") || strings.Contains(output.String(), "强制更新已开启") {
		t.Fatalf("未按更新前命令继续部署: %+v %v %s", state, err, output.String())
	}
	if f.verifyRunningContainer(t, f.newID, next) == before {
		t.Fatal("部署完成后仍是旧容器")
	}
}

func (f recoveryImages) verifyRunningContainer(t *testing.T, image, release string) string {
	t.Helper()
	info, err := f.api.ContainerInspect(t.Context(), f.target, client.ContainerInspectOptions{})
	c := info.Container
	if err != nil || c.State == nil || !c.State.Running || c.Image != image || c.Config == nil || c.Config.Labels["edo.deployment.id"] != release {
		t.Fatalf("容器未就绪或镜像、发布标识出错: %v", err)
	}
	return c.ID
}

// 旧应用忽略正常退出信号。关闭强制更新应保留旧应用，使用默认策略重新发布时应完成替换。
func TestDockerUpdateWithoutScriptIntegration(t *testing.T) {
	f := healthRecoveryImages(t)
	old := model.DeploymentRecord{
		ID: uuid.NewString(), ApplicationID: uuid.NewString(), ProjectID: uuid.NewString(), TargetID: uuid.NewString(),
		WorkloadName: f.target, HostID: model.BuiltinLocalHostID, RuntimeID: LocalEndpointID, Platform: model.DeploymentDocker,
		DeploymentPlanKind: model.DeploymentPlanDocker, Status: model.DeploymentSucceeded, ExpectedImageID: f.oldID,
	}
	deploy := func(ref, id, release string, cfg model.DockerContainerConfig) error {
		t.Helper()
		_, warning, err := f.engine.DeployPreparedContainer(WithContainerDeployment(t.Context(), &old),
			LocalEndpointID, old.TargetID, f.target, ref, ref, id, release, 3*time.Minute, cfg, RegistryAuth{}, io.Discard, io.Discard)
		if warning != nil {
			t.Fatal(warning)
		}
		return err
	}
	if err := deploy(f.oldRef, f.oldID, old.ID, model.DockerContainerConfig{Command: []string{"sh", "-c", "trap '' TERM; exec sleep 600"}}); err != nil {
		t.Fatal(err)
	}
	f.cleanupContainer(t)
	if err := f.engine.db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	before := f.verifyRunningContainer(t, f.oldID, old.ID)
	cfg := model.DockerContainerConfig{ForceUpdate: new(false), DeploymentScript: `docker run -d "${EDO_IMAGE}" sleep 600`}
	if err := deploy(f.newRef, f.newID, uuid.NewString(), cfg); !errors.Is(err, ErrContainerStopTimeout) || f.verifyRunningContainer(t, f.oldID, old.ID) != before {
		t.Fatalf("关闭开关后不应强制替换: %v", err)
	}
	cfg.ForceUpdate = nil
	next := uuid.NewString()
	if err := deploy(f.newRef, f.newID, next, cfg); err != nil || f.verifyRunningContainer(t, f.newID, next) == before {
		t.Fatalf("默认配置未自动完成更新: %v", err)
	}
}

// 手动容器没有 EDO 标识。重名和端口冲突分别验证，不能触发用户命令或停止它。
func TestDockerUpdateLeavesUnmanagedContainersAloneIntegration(t *testing.T) {
	f := healthRecoveryImages(t)
	port, err := network.ParsePort("80/tcp")
	if err != nil {
		t.Fatal(err)
	}
	api, err := f.engine.builderExecutionClient()
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	created, err := api.ContainerCreate(t.Context(), client.ContainerCreateOptions{
		Name: f.target,
		Config: &container.Config{
			Image: f.oldID, Cmd: []string{"sleep", "600"}, ExposedPorts: network.PortSet{port: {}},
		},
		HostConfig: &container.HostConfig{PortBindings: network.PortMap{port: {{HostIP: netip.MustParseAddr("127.0.0.1")}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.cleanupContainer(t)
	if _, err := api.ContainerStart(t.Context(), created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	info, err := api.ContainerInspect(t.Context(), created.ID, client.ContainerInspectOptions{})
	if err != nil || info.Container.NetworkSettings == nil || len(info.Container.NetworkSettings.Ports[port]) != 1 {
		t.Fatalf("未取得临时手动容器的监听端口: %v", err)
	}
	hostPort, err := strconv.Atoi(info.Container.NetworkSettings.Ports[port][0].HostPort)
	if err != nil {
		t.Fatal(err)
	}
	cfg := model.DockerContainerConfig{
		Command: []string{"sleep", "600"}, UpdateScript: `docker stop "${EDO_CONTAINER_ID}"`,
		PortMappings: []model.DockerPortMapping{{HostPort: hostPort, ContainerPort: 80}},
	}
	for _, name := range []string{f.target, f.target + "-other"} {
		var output bytes.Buffer
		_, _, err := f.engine.DeployPreparedContainer(t.Context(), LocalEndpointID, f.target, name,
			f.newRef, f.newRef, f.newID, uuid.NewString(), 2*time.Minute, cfg, RegistryAuth{}, &output, io.Discard)
		if name == f.target {
			if !errors.Is(err, ErrContainerOwnershipConflict) {
				t.Fatalf("没有拒绝同名手动容器: %v", err)
			}
		} else if !errors.Is(err, ErrContainerPortAllocated) || !strings.Contains(err.Error(), strconv.Itoa(hostPort)) {
			t.Fatalf("丢失 Docker 返回的端口冲突详情: %v", err)
		}
		if strings.Contains(output.String(), "自定义更新命令") || f.verifyRunningContainer(t, f.oldID, "") != created.ID {
			t.Fatal("手动容器受到影响")
		}
	}
}
