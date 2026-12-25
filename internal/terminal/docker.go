package terminal

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"edo/internal/dockerengine"
	"edo/internal/terminalwire"
)

func (s *Service) OpenDocker(ctx context.Context, endpointID, containerID, shell string, size Size) (Session, error) {
	if s == nil || s.docker == nil || strings.TrimSpace(endpointID) == "" || len(containerID) != 64 || !validSize(size) || s.maxDuration < time.Second || s.maxDuration > 24*time.Hour {
		return nil, ErrInvalidRequest
	}
	command, err := normalizeShell(shell)
	if err != nil {
		return nil, err
	}
	shell = strings.TrimPrefix(command[0], "/bin/")
	revision, err := s.docker.TerminalRevision(ctx, endpointID)
	if err != nil {
		return nil, err
	}
	api, err := s.docker.Client(ctx, endpointID)
	if err != nil {
		slog.WarnContext(ctx, "创建 Docker 终端客户端失败", "operation", "terminal_docker_client", "endpoint_id", endpointID, "err", err)
		return nil, ErrDockerInspect
	}
	initial, err := api.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		slog.WarnContext(ctx, "读取 Docker 容器状态失败", "operation", "terminal_docker_inspect", "container_id", containerID, "err", err)
		api.Close()
		if errdefs.IsNotFound(err) {
			return nil, ErrTargetNotReady
		}
		return nil, ErrDockerInspect
	}
	state := initial.Container.State
	if initial.Container.ID != containerID || state == nil || initial.Container.HostConfig == nil {
		slog.WarnContext(ctx, "Docker 终端目标身份或状态不完整", "operation", "terminal_docker_preflight", "container_id", containerID)
		api.Close()
		return nil, ErrTargetNotReady
	}
	if reason := dockerengine.ContainerTerminalCondition(initial.Container); reason != nil {
		slog.WarnContext(ctx, "Docker 目标不满足受控终端运行条件", "operation", "terminal_docker_preflight", "endpoint_id", endpointID, "container_id", containerID, "err", reason)
		api.Close()
		if reason == dockerengine.ErrTerminalInit || reason == dockerengine.ErrTerminalPID {
			return nil, errors.Join(reason, ErrDockerTerminalConditions)
		}
		return nil, errors.Join(reason, ErrTargetNotReady)
	}
	checkPreparation := func(probe context.Context) error {
		if err := executionAuthorized(probe, true); err != nil {
			return err
		}
		current, err := s.docker.TerminalRevision(probe, endpointID)
		if err != nil {
			return err
		}
		if current != revision {
			return ErrTargetNotReady
		}
		status, err := api.ContainerInspect(probe, containerID, client.ContainerInspectOptions{})
		if err != nil {
			return err
		}
		stateNow := status.Container.State
		if status.Container.ID != containerID || stateNow == nil || !stateNow.Running || stateNow.Paused || stateNow.Restarting || stateNow.Pid != state.Pid || stateNow.StartedAt != state.StartedAt {
			return ErrTargetNotReady
		}
		return nil
	}
	preparation, cancelPreparation := context.WithTimeout(ctx, 30*time.Second)
	helperPath, err := s.prepareDockerHelper(preparation, api, containerID, initial.Container.Image, checkPreparation, initial.Container)
	cancelPreparation()
	if err != nil {
		api.Close()
		return nil, s.dockerPreparationError(ctx, containerID, err)
	}
	if err := checkPreparation(ctx); err != nil {
		api.Close()
		return nil, err
	}
	// 外层仅传协议，PTY、尺寸和 Shell 由校验后的受控工具维护；不写入 Env 或提权。
	created, err := api.ExecCreate(ctx, containerID, client.ExecCreateOptions{TTY: false, AttachStdin: true, AttachStderr: true, AttachStdout: true, Privileged: false, Cmd: []string{helperPath, "controller"}})
	if err != nil {
		slog.WarnContext(ctx, "创建 Docker 受控终端失败", "operation", "terminal_docker_exec_create", "container_id", containerID, "err", err)
		api.Close()
		return nil, ErrDockerExecCreate
	}
	if _, err := hex.DecodeString(created.ID); err != nil || len(created.ID) != 64 {
		slog.WarnContext(ctx, "Docker 返回的终端执行身份无效", "operation", "terminal_docker_exec_identity", "container_id", containerID)
		api.Close()
		return nil, ErrTargetNotReady
	}
	attached, err := api.ExecAttach(ctx, created.ID, client.ExecAttachOptions{TTY: false})
	if err != nil {
		slog.WarnContext(ctx, "Docker 受控终端工具无法启动", "operation", "terminal_docker_attach", "container_id", containerID, "exec_id", created.ID, "err", err)
		api.Close()
		return nil, ErrDockerTerminalUnavailable
	}
	session := newDockerSession(ctx, attached.Conn, attached.Reader, attached.Close, api.Close, func(probe context.Context) (client.ExecInspectResult, error) {
		return api.ExecInspect(probe, created.ID, client.ExecInspectOptions{})
	}, created.ID, containerID)
	if err := session.start(ctx, terminalwire.Message{Type: "start", Shell: shell, Rows: size.Rows, Cols: size.Columns, MaxMS: s.maxDuration.Milliseconds(), LeaseMS: terminalwire.LeaseMS}); err != nil {
		slog.WarnContext(ctx, "Docker 受控终端工具未就绪", "operation", "terminal_docker_handshake", "endpoint_id", endpointID, "container_id", containerID, "exec_id", created.ID, "err", err)
		if closeErr := session.Close(); closeErr != nil {
			slog.WarnContext(context.WithoutCancel(ctx), "打开失败后的受控终端回收未确认", "operation", "terminal_docker_open_cleanup", "exec_id", created.ID, "err", closeErr)
		}
		if errors.Is(err, ErrDockerTerminalTimeout) {
			return nil, ErrDockerTerminalTimeout
		}
		return nil, ErrDockerHandshake
	}
	if err := executionAuthorized(ctx, true); err != nil {
		slog.WarnContext(ctx, "终端就绪时执行授权已失效", "operation", "terminal_docker_ready_authorization", "container_id", containerID, "err", err)
		_ = session.Close()
		return nil, err
	}
	opened, err := api.ExecInspect(ctx, created.ID, client.ExecInspectOptions{})
	if err != nil || opened.ID != created.ID || opened.ContainerID != containerID || !opened.Running {
		slog.WarnContext(ctx, "打开后的 Docker 终端执行身份不匹配", "operation", "terminal_docker_exec_open_identity", "container_id", containerID, "exec_id", created.ID, "err", err)
		_ = session.Close()
		return nil, ErrTargetNotReady
	}
	check := func(probe context.Context) error {
		current, err := s.docker.TerminalRevision(probe, endpointID)
		if err != nil {
			return err
		}
		if current != revision {
			return ErrTargetNotReady
		}
		now, err := api.ContainerInspect(probe, containerID, client.ContainerInspectOptions{})
		if err != nil {
			return err
		}
		x := now.Container.State
		if now.Container.ID != containerID || x == nil || !x.Running || x.Paused || x.Restarting || x.Pid != state.Pid || x.StartedAt != state.StartedAt || now.Container.RestartCount != initial.Container.RestartCount {
			return ErrTargetNotReady
		}
		return nil
	}
	if err := check(ctx); err != nil {
		_ = session.Close()
		return nil, err
	}
	return guardResourceSession(ctx, session, check, 2*time.Second), nil
}
