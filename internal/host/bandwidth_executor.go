package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	bandwidthExecutorDir     = "/run/edo-bandwidth"
	bandwidthExecutorSocket  = bandwidthExecutorDir + "/agent.sock"
	bandwidthExecutorGroup   = 10001
	bandwidthExecutorLimit   = 4096
	bandwidthExecutorTimeout = 5 * time.Second
)

type bandwidthExecutorReply struct {
	Code   string
	Result bandwidthResult
}

// 列表读取只检查挂载和权限；实际执行时另行连接，不能回退到 API 所在的网络。
func bandwidthExecutorAvailable() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	for path, mode := range map[string]os.FileMode{
		bandwidthExecutorDir:    os.ModeDir | 0750,
		bandwidthExecutorSocket: os.ModeSocket | 0660,
	} {
		info, err := os.Lstat(path)
		if err != nil || info.Mode() != mode {
			return false
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 || stat.Gid != bandwidthExecutorGroup {
			return false
		}
	}
	return true
}

func runBandwidthExecutor(ctx context.Context, op bandwidthOperation) (bandwidthResult, error) {
	if !bandwidthExecutorAvailable() {
		return bandwidthResult{}, ErrBandwidthExecutor
	}
	return callBandwidthExecutor(ctx, bandwidthExecutorSocket, op)
}

// 每条连接恰好一次请求和响应。发送方半关闭后再解码，拒绝附加字段、多条命令和超长输入。
func readBandwidthMessage(r io.Reader, value any) error {
	data, err := io.ReadAll(io.LimitReader(r, bandwidthExecutorLimit+1))
	if err != nil {
		return err
	}
	if len(data) > bandwidthExecutorLimit {
		return errBandwidthPrerequisite
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil || d.Decode(new(any)) != io.EOF {
		return errBandwidthPrerequisite
	}
	return nil
}

func callBandwidthExecutor(ctx context.Context, path string, op bandwidthOperation) (bandwidthResult, error) {
	if _, err := op.arguments(); err != nil {
		return bandwidthResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, bandwidthExecutorTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return bandwidthResult{}, errors.Join(ErrBandwidthExecutor, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	var reply bandwidthExecutorReply
	if err = conn.SetDeadline(deadline); err == nil {
		err = json.NewEncoder(conn).Encode(op)
	}
	if err == nil {
		err = conn.(*net.UnixConn).CloseWrite()
	}
	if err == nil {
		err = readBandwidthMessage(conn, &reply)
	}
	if err != nil {
		return bandwidthResult{}, errors.Join(ErrBandwidthExecutor, err)
	}
	switch reply.Code {
	case "ok":
		if reply.Result.validFor(op) {
			return reply.Result, nil
		}
	case "unsupported":
		return bandwidthResult{}, ErrBandwidthExecutor
	case "conflict":
		return bandwidthResult{}, errBandwidthConflict
	case "prerequisite":
		return bandwidthResult{}, errBandwidthPrerequisite
	}
	return bandwidthResult{}, ErrBandwidthExecutor
}

// RunBandwidthExecutor 由独立的 Linux 进程运行。命名卷只向 API 开放套接字，
// 状态目录仅执行器可读写。锁随进程退出释放，避免第二实例清除正在使用的套接字。
func RunBandwidthExecutor(ctx context.Context) error {
	if err := startBandwidthExecutor(ctx); err != nil {
		slog.ErrorContext(ctx, "宿主带宽执行器未就绪", "operation", "host_bandwidth_executor_start", "err", err)
		return errors.Join(ErrBandwidthExecutor, err)
	}
	return nil
}

func startBandwidthExecutor(ctx context.Context) error {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || os.Getegid() != bandwidthExecutorGroup {
		return errors.New("请核对执行器运行系统、用户和用户组")
	}
	for _, dir := range []string{bandwidthExecutorDir, bandwidthExecutorDir + "/state"} {
		mode := os.FileMode(0700)
		if dir == bandwidthExecutorDir {
			mode = 0750
		}
		if err := os.Mkdir(dir, mode); err != nil && !os.IsExist(err) {
			return err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
			return errors.New("执行器工作目录归属或权限不安全")
		}
		if stat.Gid != bandwidthExecutorGroup {
			// 目录属主可将组改成自己的主组，无需额外授予修改属主的权限。
			if err := os.Chown(dir, -1, bandwidthExecutorGroup); err != nil {
				return err
			}
		}
		if err := os.Chmod(dir, mode); err != nil {
			return err
		}
	}
	lock, err := os.Open(bandwidthExecutorDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	if info, err := os.Lstat(bandwidthExecutorSocket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("执行器通信路径已被占用")
		}
		if err := os.Remove(bandwidthExecutorSocket); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: bandwidthExecutorSocket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err = os.Chmod(bandwidthExecutorSocket, 0660); err != nil {
		return err
	}
	if !bandwidthExecutorAvailable() {
		return ErrBandwidthExecutor
	}
	// Docker Desktop 和 WSL 的内核网卡不等于用户的宿主网卡。保持协议可用，
	// 但拒绝所有操作，避免误报虚拟机地址或反复重启服务。
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	handler := executeBandwidthOperation
	if err != nil || !bandwidthKernelSupported(string(release)) {
		slog.WarnContext(ctx, "当前系统无法管理部署主机网卡", "operation", "host_bandwidth_executor_kernel", "err", err)
		handler = func(context.Context, bandwidthOperation) (bandwidthResult, error) {
			return bandwidthResult{}, ErrBandwidthExecutor
		}
	}
	return serveBandwidthExecutor(ctx, listener, handler)
}

func bandwidthKernelSupported(release string) bool {
	release = strings.ToLower(strings.TrimSpace(release))
	return release != "" && !strings.Contains(release, "linuxkit") && !strings.Contains(release, "docker-desktop") && !strings.Contains(release, "microsoft")
}

func serveBandwidthExecutor(ctx context.Context, listener *net.UnixListener, run func(context.Context, bandwidthOperation) (bandwidthResult, error)) error {
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	var group sync.WaitGroup
	defer group.Wait()
	slots := make(chan struct{}, 4)
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		group.Go(func() {
			defer func() { <-slots }()
			defer conn.Close()
			request, cancel := context.WithTimeout(ctx, bandwidthExecutorTimeout)
			defer cancel()
			closeConn := context.AfterFunc(request, func() { _ = conn.Close() })
			defer closeConn()
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			var op bandwidthOperation
			reply := bandwidthExecutorReply{Code: "failed"}
			err := readBandwidthMessage(conn, &op)
			if err == nil {
				_, err = op.arguments()
			}
			if err == nil {
				reply.Result, err = run(request, op)
			}
			if err == nil {
				reply.Code = "ok"
			} else {
				// 不能记录未校验的请求体或命令输出。
				slog.WarnContext(ctx, "宿主带宽操作失败", "operation", "host_bandwidth_executor_run", "err", err)
				switch {
				case errors.Is(err, ErrBandwidthExecutor):
					reply.Code = "unsupported"
				case errors.Is(err, errBandwidthConflict):
					reply.Code = "conflict"
				case errors.Is(err, errBandwidthPrerequisite):
					reply.Code = "prerequisite"
				}
			}
			if err := json.NewEncoder(conn).Encode(reply); err != nil && request.Err() == nil {
				slog.WarnContext(ctx, "发送宿主带宽结果失败", "operation", "host_bandwidth_executor_reply", "err", err)
			}
		})
	}
}

// 不解释来自套接字的命令。脚本固定在二进制中，网卡、限速、放行网段只作为位置参数。
func executeBandwidthOperation(ctx context.Context, op bandwidthOperation) (bandwidthResult, error) {
	args, err := op.arguments()
	if err != nil {
		return bandwidthResult{}, err
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", bandwidthScript, "edo"}, args...)...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "EDO_BANDWIDTH_LOCAL=1"}
	cmd.WaitDelay = 250 * time.Millisecond
	output := &resourceOutput{limit: 128}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return bandwidthResult{}, ctx.Err()
		}
		if status, ok := errors.AsType[*exec.ExitError](err); ok {
			return bandwidthResult{}, bandwidthExitError(status.ExitCode())
		}
		return bandwidthResult{}, fmt.Errorf("启动限速工具失败: %w", err)
	}
	if output.exceeded {
		return bandwidthResult{}, errBandwidthPrerequisite
	}
	return parseBandwidthResult(op, output.buffer.String())
}
