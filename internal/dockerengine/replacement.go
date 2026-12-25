package dockerengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"edo/internal/model"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

type containerDeploymentKey struct{}

type containerDeployment struct {
	projectID, applicationID, hostID string
}

// WithContainerDeployment 只传递本次已鉴权的发布身份，不从命令或用户提供的容器标签推断应用。
func WithContainerDeployment(ctx context.Context, record *model.DeploymentRecord) context.Context {
	return context.WithValue(ctx, containerDeploymentKey{}, containerDeployment{record.ProjectID, record.ApplicationID, record.HostID})
}

// 同名、同端口或镜像相同都不能证明是同一个应用。旧发布 UUID 必须能反查到同一位置的成功记录。
func (s *Service) verifyContainerOwner(ctx context.Context, old container.InspectResponse, runtimeID, targetID, name string, custom bool) error {
	if old.ID == "" || old.Config == nil || old.Config.Labels["edo.managed"] != "true" ||
		old.Config.Labels["edo.deployment.target.id"] != targetID || strings.TrimPrefix(old.Name, "/") != strings.TrimPrefix(name, "/") {
		return ErrContainerOwnershipConflict
	}
	owner, ok := ctx.Value(containerDeploymentKey{}).(containerDeployment)
	if !custom && (!ok || owner.applicationID == "") {
		return nil
	}
	previousID := old.Config.Labels["edo.deployment.id"]
	if previousID == "" || owner.applicationID == "" || owner.projectID == "" || runtimeID == "" || targetID == "" {
		return ErrContainerOwnershipConflict
	}
	var previous model.DeploymentRecord
	err := s.db.WithContext(ctx).Select("uuid, expected_image_id").
		Where("uuid = ? AND project_id = ? AND application_id = ? AND host_id = ? AND runtime_id = ?", previousID, owner.projectID, owner.applicationID, owner.hostID, runtimeID).
		Where("target_id = ? AND workload_name = ? AND platform = ? AND status = ? AND runtime_deleted_at IS NULL", targetID, strings.TrimPrefix(name, "/"), model.DeploymentDocker, model.DeploymentSucceeded).
		Take(&previous).Error
	if err != nil || previous.ExpectedImageID != "" && previous.ExpectedImageID != old.Image {
		slog.WarnContext(ctx, "无法确认 Docker 容器的发布归属", "operation", "docker_verify_deployment_owner",
			"application_id", owner.applicationID, "runtime_id", runtimeID, "container_id", old.ID, "err", err)
		return ErrContainerOwnershipConflict
	}
	return nil
}

// 更新命令只处理旧实例。命令结束后按原 ID 复查，不按名称查找并接管其他进程创建的新容器。
func (s *Service) runContainerUpdate(ctx context.Context, api *client.Client, endpointID string, old container.InspectResponse,
	image, targetID, deploymentID, script string, stdout, stderr io.Writer,
) (container.InspectResponse, error) {
	owner, _ := ctx.Value(containerDeploymentKey{}).(containerDeployment)
	steps, err := dockerUpdateCommandArguments(script, image, strings.TrimPrefix(old.Name, "/"), targetID, deploymentID, owner.applicationID, old.ID, old.Image)
	if err != nil {
		return old, containerDeploymentError(ErrContainerConfigInvalid, err)
	}
	if stdout != nil {
		_, _ = fmt.Fprintln(stdout, "[EDO] 已核对同一主机上的应用实例，正在执行自定义更新命令")
	}
	commandErr := s.runDockerHostCommand(ctx, api, endpointID, steps, stdout, stderr)
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), directContainerReconcileWait)
	defer cancel()
	result, inspectErr := api.ContainerInspect(checkCtx, old.ID, client.ContainerInspectOptions{})
	after := result.Container
	if commandErr != nil {
		slog.ErrorContext(ctx, "自定义更新命令执行失败", "operation", "docker_update_command", "container_id", old.ID, "err", commandErr, "inspect_error", inspectErr)
		var restoreErr error
		if inspectErr == nil && sameReplacementContainer(old, after) && old.State != nil && old.State.Running && containerStopped(after) {
			restoreErr = restoreStoppedContainer(ctx, api, old.ID, strings.TrimPrefix(old.Name, "/"))
		}
		return old, deploymentErrorWithRollback(containerDeploymentError(ErrContainerUpdateCommandFailed, commandErr), restoreErr)
	}
	if errdefs.IsNotFound(inspectErr) {
		if stdout != nil {
			_, _ = fmt.Fprintln(stdout, "[EDO] 更新命令已移除旧容器，继续创建新容器，无法自动恢复原容器")
		}
		return container.InspectResponse{}, nil
	}
	if inspectErr != nil {
		return old, containerDeploymentError(ErrContainerInspectFailed, inspectErr)
	}
	if !sameReplacementContainer(old, after) {
		return old, ErrContainerOwnershipConflict
	}
	return after, nil
}

func sameReplacementContainer(old, c container.InspectResponse) bool {
	return old.Name == c.Name && matchesRollbackContainer(c, ContainerRollbackIdentity{
		ContainerID: old.ID, ImageID: old.Image, TargetID: old.Config.Labels["edo.deployment.target.id"],
		DeploymentID: old.Config.Labels["edo.deployment.id"],
	})
}

func containerStopped(c container.InspectResponse) bool {
	return c.State != nil && !c.State.Running && !c.State.Restarting && !c.State.Paused &&
		(c.State.Status == container.StateExited || c.State.Status == container.StateCreated)
}

// Docker 的 stop 超时控制何时从正常退出升级为强制终止。HTTP 等待时间和
// 引擎最终释放进程、端口的时间不同，不能以一次请求超时判断替换失败。
func stopContainerForReplacement(ctx context.Context, api *client.Client, old container.InspectResponse, force bool, output io.Writer) error {
	if containerStopped(old) {
		if output != nil {
			_, _ = fmt.Fprintln(output, "[EDO] 旧容器已停止，继续部署")
		}
		return nil
	}
	grace := -1
	if force {
		grace = directContainerStopGrace
	}
	if output != nil {
		if force {
			_, _ = fmt.Fprintf(output, "[EDO] 强制更新已开启，旧容器未在 %d 秒内退出时由 Docker 强制停止\n", grace)
		} else {
			_, _ = fmt.Fprintln(output, "[EDO] 强制更新已关闭，仅等待旧容器正常退出")
		}
	}
	stopCtx, cancel := context.WithTimeout(ctx, directContainerStopGrace*time.Second+directContainerStopRequestWait)
	_, stopErr := api.ContainerStop(stopCtx, old.ID, client.ContainerStopOptions{Timeout: &grace})
	cancel()
	wait := directContainerReconcileWait
	timedOut := errors.Is(stopErr, context.DeadlineExceeded) || errors.Is(stopErr, context.Canceled)
	retry := force && (timedOut || stopErr == nil)
	if retry && ctx.Err() == nil {
		// 引擎仍可能在完成 SIGKILL 和清理。只读等待，不重复发停止信号或删除旧容器。
		wait = time.Minute
		if timedOut && output != nil {
			_, _ = fmt.Fprintln(output, "[EDO] Docker 停止请求超时，正在确认旧容器是否已退出")
		}
	}
	inspect := func(c context.Context) (client.ContainerInspectResult, error) {
		return api.ContainerInspect(c, old.ID, client.ContainerInspectOptions{})
	}
	checkCtx, finish := context.WithTimeout(ctx, wait)
	checkErr := verifyReplacementStop(checkCtx, old, inspect, retry, directContainerPollInterval)
	finish()
	if ctx.Err() != nil && old.State != nil && old.State.Running {
		// 停止请求已送达时，取消发布也不能直接丢下已经停止的旧容器。
		reconcile, cancel := context.WithTimeout(context.WithoutCancel(ctx), directContainerReconcileWait)
		checkErr = verifyReplacementStop(reconcile, old, inspect, false, 0)
		cancel()
		if checkErr == nil {
			return deploymentErrorWithRollback(ctx.Err(), restoreStoppedContainer(ctx, api, old.ID, strings.TrimPrefix(old.Name, "/")))
		}
	}
	if checkErr == nil {
		return nil
	}
	slog.ErrorContext(ctx, "未能确认旧 Docker 容器已停止", "operation", "docker_stop_for_replacement",
		"container_id", old.ID, "force_update", force, "stop_error", stopErr, "inspect_error", checkErr)
	if errors.Is(checkErr, ErrContainerOwnershipConflict) {
		return ErrContainerOwnershipConflict
	}
	if timedOut || errors.Is(checkErr, context.DeadlineExceeded) {
		return ErrContainerStopTimeout
	}
	return ErrContainerStopFailed
}

func verifyReplacementStop(ctx context.Context, old container.InspectResponse, inspect containerInspectFunc, retry bool, interval time.Duration) error {
	for {
		checkCtx, cancel := context.WithTimeout(ctx, directContainerReconcileWait)
		result, err := inspect(checkCtx)
		cancel()
		if err == nil {
			c := result.Container
			if !sameReplacementContainer(old, c) {
				return ErrContainerOwnershipConflict
			}
			if c.State == nil {
				return ErrContainerInspectFailed
			}
			if containerStopped(c) {
				return nil
			}
			if !retry {
				return fmt.Errorf("旧容器尚未停止，状态为 %s", c.State.Status)
			}
		} else if !retry || !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
