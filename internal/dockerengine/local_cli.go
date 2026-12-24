package dockerengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/moby/moby/client"

	"edo/internal/model"
)

// ManualCLIConnection 只提供手动命令所需的连接位置，不返回证书内容或临时会话环境。
func (s *Service) ManualCLIConnection(ctx context.Context) (host, certificateDirectory, tlsVerify string, err error) {
	defer func() {
		if err != nil {
			slog.WarnContext(ctx, "读取手动命令 Docker 连接位置失败", "operation", "docker_manual_cli_connection", "err", err)
		}
	}()
	endpoint, err := s.Find(ctx, LocalEndpointID)
	if err != nil {
		return "", "", "", err
	}
	if !endpoint.IsActive {
		return "", "", "", ErrEndpointNotFound
	}
	api, err := s.BuilderClient()
	if err != nil {
		return "", "", "", err
	}
	defer api.Close()
	host = api.DaemonHost()
	parsed, parseErr := url.Parse(host)
	if parseErr != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", "", ErrInvalidEndpoint
	}
	certificateDirectory = strings.TrimSpace(s.config.DockerBuilderTLSCertPath)
	if certificateDirectory != "" {
		tlsVerify = "1"
	}
	if strings.TrimSpace(s.config.DockerBuilderHost) == "" {
		certificateDirectory = os.Getenv("DOCKER_CERT_PATH")
		if certificateDirectory != "" && os.Getenv("DOCKER_TLS_VERIFY") != "" {
			tlsVerify = "1"
		}
	}
	return host, certificateDirectory, tlsVerify, nil
}

// LocalCLIEnvironment 与本地 Docker SDK 共用连接及项目边界，CLI 不继承用户的 Docker Context。
// 返回环境仅供子进程使用，禁止写入任务、日志或 API 响应。
func (s *Service) LocalCLIEnvironment(ctx context.Context) (environment []string, revision string, cleanup func(), err error) {
	cleanup = func() {}
	endpoint, err := s.Find(ctx, LocalEndpointID)
	if err != nil || !endpoint.IsActive {
		if err == nil {
			err = ErrEndpointNotFound
		}
		return nil, "", cleanup, err
	}
	revision, err = s.TerminalRevision(ctx, LocalEndpointID)
	if err != nil {
		return nil, "", cleanup, err
	}
	api, err := s.BuilderClient()
	if err != nil {
		return nil, "", cleanup, err
	}
	host := api.DaemonHost()
	_ = api.Close()
	environment, cleanup, err = s.composeCLIEnvironment(endpoint, "", RegistryAuth{})
	if err != nil {
		cleanup()
		return nil, "", func() {}, err
	}
	filtered := environment[:0]
	digest := sha256.New()
	_, _ = digest.Write([]byte(revision))
	certPath := ""
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "DOCKER_HOST", "DOCKER_CONTEXT":
			continue
		case "DOCKER_CONFIG":
		case "DOCKER_CERT_PATH":
			certPath = value
			_, _ = digest.Write([]byte(entry))
		default:
			if strings.HasPrefix(key, "DOCKER_") {
				_, _ = digest.Write([]byte(entry))
			}
		}
		filtered = append(filtered, entry)
	}
	environment = append(filtered, "DOCKER_HOST="+host)
	_, _ = digest.Write([]byte(host))
	if certPath != "" {
		for _, name := range []string{"ca.pem", "cert.pem", "key.pem"} {
			data, readErr := os.ReadFile(filepath.Join(certPath, name))
			if readErr != nil {
				cleanup()
				return nil, "", func() {}, readErr
			}
			_, _ = digest.Write(data)
		}
	}
	return environment, hex.EncodeToString(digest.Sum(nil)), cleanup, nil
}

func (s *Service) executeLocalDockerSteps(ctx context.Context, apiClient *client.Client, steps []dockerCommandStep, stdout, stderr io.Writer) error {
	env, _, cleanup, err := s.LocalCLIEnvironment(ctx)
	if err != nil {
		return err
	}
	defer cleanup()

	// 按需启动一次临时容器，串联的普通命令共享临时文件，不能读写 API 的数据目录。
	var helperID string
	defer func() {
		if helperID != "" {
			removeScriptContainer(apiClient, helperID)
		}
	}()
	return executeDockerSteps(ctx, steps, func(args []string) error {
		if args[0] != "docker" {
			if helperID == "" {
				helperID, err = startDockerCommandHelper(ctx, apiClient, env, stdout, stderr)
				if err != nil {
					return err
				}
			}
			args = []string{"docker", "exec", helperID, "/bin/sh", "-c", renderDockerCommand(args)}
		}
		return runLocalDockerCLI(ctx, env, stdout, stderr, args[1:]...)
	})
}

func runLocalDockerCLI(ctx context.Context, env []string, stdout, stderr io.Writer, args ...string) error {
	process := exec.CommandContext(ctx, "docker", args...)
	process.Stdout, process.Stderr = stdout, stderr
	process.Env = env
	return process.Run()
}

func startDockerCommandHelper(ctx context.Context, apiClient *client.Client, env []string, stdout, stderr io.Writer) (string, error) {
	imageID, err := ensureScriptRuntimeImage(ctx, apiClient, model.DefaultRuntimeImage, "", stdout)
	if err != nil {
		return "", err
	}
	options := scriptContainerCreateOptions(ScriptContainerInput{Image: model.DefaultRuntimeImage}, imageID)
	options.Config.WorkingDir = "/tmp"
	options.Config.Entrypoint = []string{"/bin/sleep"}
	// 与部署超时上限一致，进程意外退出时临时容器也会自行终止并移除。
	options.Config.Cmd = []string{"7200"}
	options.HostConfig.AutoRemove = true
	options.HostConfig.Mounts = nil
	created, err := apiClient.ContainerCreate(ctx, options)
	if err != nil {
		return "", fmt.Errorf("创建部署命令临时容器失败: %w", err)
	}
	// 启动与后续 docker run、exec 共用部署的总时限，避免短请求超时后容器仍在启动。
	if err := runLocalDockerCLI(ctx, env, io.Discard, stderr, "start", created.ID); err != nil {
		removeScriptContainer(apiClient, created.ID)
		return "", fmt.Errorf("启动部署命令临时容器失败: %w", err)
	}
	return created.ID, nil
}
