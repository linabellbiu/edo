package dockerengine

import (
	"errors"

	"github.com/moby/moby/api/types/container"
)

var (
	ErrTerminalPaused     = errors.New("容器已暂停，请恢复后再连接")
	ErrTerminalRestarting = errors.New("容器正在重启，请稍后再连接")
	ErrTerminalStopped    = errors.New("容器未运行，请启动后再连接")
	ErrTerminalInit       = errors.New("容器未启用 init，请启用后重新部署")
	ErrTerminalPID        = errors.New("容器终端需要独立的 PID 命名空间")
)

// ContainerTerminalCondition 供后台快照和终端实时预检共用。未知配置由实时预检拒绝。
func ContainerTerminalCondition(c container.InspectResponse) error {
	switch {
	case c.State == nil:
		return nil
	case c.State.Paused:
		return ErrTerminalPaused
	case c.State.Restarting:
		return ErrTerminalRestarting
	case !c.State.Running:
		return ErrTerminalStopped
	case c.HostConfig == nil:
		return nil
	case c.HostConfig.Init == nil || !*c.HostConfig.Init:
		return ErrTerminalInit
	case !c.HostConfig.PidMode.IsPrivate():
		return ErrTerminalPID
	default:
		return nil
	}
}

func containerTerminalReason(c container.InspectResponse) string {
	if err := ContainerTerminalCondition(c); err != nil {
		return err.Error()
	}
	return ""
}
