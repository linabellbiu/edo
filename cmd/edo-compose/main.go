// edo-compose 只在可能创建网络时执行本机检查，服务生命周期仍交给 Docker Compose。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type reader func(action, name string, args ...string) ([]byte, error)

func readCommand(action, name string, args ...string) ([]byte, error) {
	timeout := 15 * time.Second
	if slices.Contains(args, "config") {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s超时，请检查本机服务后重试", action)
	}
	if err != nil {
		// 配置正文、命令参数和子进程输出可能含凭据，仅记录可执行文件及退出状态。
		return nil, fmt.Errorf("%s失败，请检查命令及当前用户的访问权限（%s）：%w", action, name, err)
	}
	return output, nil
}

func localEndpoint(read reader) (string, error) {
	endpoint := os.Getenv("DOCKER_HOST")
	if endpoint == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		raw, err := read("读取 Docker 上下文", "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		if err != nil {
			return "", err
		}
		endpoint = strings.TrimSpace(string(raw))
	}
	path, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok || !filepath.IsAbs(path) || path == "/" || strings.ContainsAny(path, "\r\n") {
		return "", errors.New("自动选择子网仅支持本机 Docker Unix 套接字，请先切换到本机 Docker 上下文")
	}
	return endpoint, nil
}

func splitArgs(args []string) ([]string, []string, error) {
	var flags []string
	hasFile := false
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		key, val, inline := strings.Cut(args[0], "=")
		args = args[1:]
		switch key {
		case "-f", "--file", "-p", "--project-name", "--project-directory", "--env-file", "--profile":
		default:
			return nil, nil, errors.New("不支持此全局选项，请核对启动参数")
		}
		if !inline {
			if len(args) == 0 {
				return nil, nil, fmt.Errorf("缺少选项 %s 的值", key)
			}
			val, args = args[0], args[1:]
		}
		if key == "-f" || key == "--file" {
			if val == "-" {
				return nil, nil, errors.New("请通过 -f 指定可重复读取的 Compose 文件")
			}
			hasFile = true
		}
		flags = append(flags, key, val)
	}
	if len(args) == 0 {
		return nil, nil, errors.New("使用 ./edo-compose check 检查网络，或 ./edo-compose up -d 启动")
	}
	if !hasFile {
		flags = append(flags, "-f", "docker-compose.yml")
		if info, err := os.Stat("docker-compose.override.yml"); err == nil && info.Mode().IsRegular() {
			flags = append(flags, "-f", "docker-compose.override.yml")
		}
	}
	return flags, args, nil
}

func run(args []string, read reader, invoke func([]string) error) error {
	flags, action, err := splitArgs(args)
	if err != nil {
		return err
	}
	switch action[0] {
	case "check", "up", "run", "create", "watch":
	default:
		return invoke(append(append([]string{"compose"}, flags...), action...))
	}
	endpoint, err := localEndpoint(read)
	if err != nil {
		return err
	}
	rows, err := hostRoutes(read)
	if err != nil {
		return err
	}
	routes := filterRoutes(rows)
	if len(routes) == 0 {
		return errors.New("未找到本机非默认 IPv4 路由，无法安全选择子网")
	}
	networks, err := dockerNetworks(read, endpoint)
	if err != nil {
		return err
	}
	// 检查和启动使用同一个本机 Docker 连接。
	base := append([]string{"--host", endpoint, "compose"}, flags...)
	data, err := read("读取 Compose 配置", "docker", append(base, "config", "--format", "json")...)
	if err != nil {
		return err
	}
	var cfg project
	if err := json.Unmarshal(data, &cfg); err != nil {
		return errors.New("无法解析 Compose 网络配置，请检查项目文件")
	}
	overrides, report, err := plan(cfg, routes, networks)
	if err != nil {
		return err
	}
	for _, line := range report {
		fmt.Fprintln(os.Stderr, line)
	}
	changes := composeOverrides(cfg, overrides, func() string { return detectHostAddress(rows, networks) })
	if runtime.GOOS == "darwin" {
		macBandwidthOverrides(changes, cfg, rows, networks, interfaceAddresses)
	}
	if len(changes) > 0 {
		data, err := json.Marshal(changes)
		if err != nil {
			return fmt.Errorf("生成 Compose 临时配置失败：%w", err)
		}
		dir, err := os.MkdirTemp("", "edo-net-")
		if err != nil {
			return fmt.Errorf("创建临时网络配置目录失败：%w", err)
		}
		defer os.RemoveAll(dir)
		file := filepath.Join(dir, "networks.json")
		if err := os.WriteFile(file, data, 0600); err != nil {
			return fmt.Errorf("写入 Compose 临时配置失败：%w", err)
		}
		base = append(base, "-f", file)
	}
	if action[0] == "check" {
		action = []string{"config", "--quiet"}
	}
	return invoke(append(base, action...))
}

func main() {
	err := run(os.Args[1:], readCommand, func(args []string) error {
		cmd := exec.Command("docker", args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("执行 Docker Compose 失败：%w", err)
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if status, ok := errors.AsType[*exec.ExitError](err); ok && status.ExitCode() > 0 {
			os.Exit(status.ExitCode())
		}
		os.Exit(1)
	}
}
