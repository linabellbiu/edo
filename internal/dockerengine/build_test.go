package dockerengine

import (
	"archive/tar"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

func TestCreateBuildContextAppliesDockerIgnore(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"Dockerfile":    "FROM scratch\nCOPY kept.txt /\n",
		".dockerignore": "ignored.txt\n",
		"kept.txt":      "kept",
		"ignored.txt":   "ignored",
		".git/config":   "secret repository metadata",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	archive, err := createBuildContext(root, "Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		name := archive.Name()
		_ = archive.Close()
		_ = os.Remove(name)
	}()
	found := map[string]bool{}
	reader := tar.NewReader(archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		found[header.Name] = true
	}
	for _, expected := range []string{"Dockerfile", ".dockerignore", "kept.txt"} {
		if !found[expected] {
			t.Fatalf("构建上下文缺少 %s: %+v", expected, found)
		}
	}
	for _, excluded := range []string{"ignored.txt", ".git", ".git/config"} {
		if found[excluded] {
			t.Fatalf("构建上下文不应包含 %s", excluded)
		}
	}
}

func TestCreateBuildContextRejectsDockerfileOutsideContext(t *testing.T) {
	root := t.TempDir()
	if _, err := createBuildContext(root, "../Dockerfile"); err == nil {
		t.Fatal("未拒绝构建上下文外的 Dockerfile")
	}
}

func TestMatchingRepoDigestUsesPushedRepository(t *testing.T) {
	expected := "registry.example.com/team/api@sha256:" + strings.Repeat("b", 64)
	other := "mirror.example.com/team/api@sha256:" + strings.Repeat("a", 64)
	if actual := matchingRepoDigest("registry.example.com/team/api:commit", []string{other, expected}); actual != expected {
		t.Fatalf("没有按刚推送的仓库筛选摘要: %q", actual)
	}
	if actual := matchingRepoDigest("registry.example.com/team/api:commit", []string{other}); actual != "" {
		t.Fatalf("不得返回其他仓库的摘要: %q", actual)
	}
}

func TestRetryableBuildErrorUsesDockerBoundaryClassification(t *testing.T) {
	transient := &buildExecutionError{cause: errors.New("registry unavailable"), retryable: true}
	permanent := &buildExecutionError{cause: errors.New("Dockerfile invalid")}
	if !IsRetryableBuildError(transient) || IsRetryableBuildError(permanent) {
		t.Fatal("Docker 构建错误类型的重试分类错误")
	}
	if !IsRetryableBuildError(context.DeadlineExceeded) || IsRetryableBuildError(context.Canceled) {
		t.Fatal("构建超时可以重试，但主动取消不得自动重试")
	}
	for _, message := range []string{
		"unexpected status from POST request: 429 Too Many Requests",
		"server returned HTTP 503 Service Unavailable",
	} {
		if !transientRegistryStatusPattern.MatchString(message) {
			t.Fatalf("没有识别镜像仓库临时状态: %q", message)
		}
	}
	if transientRegistryStatusPattern.MatchString("Dockerfile parse error at line 500") {
		t.Fatal("Dockerfile 错误不得因普通数字被误判为临时故障")
	}
	for _, message := range []string{
		`failed to do request: Head "https://registry-1.docker.io/v2/library/alpine/manifests/3.21": EOF`,
		`failed to authorize: failed to fetch anonymous token: Get "https://auth.docker.io/token": net/http: TLS handshake timeout`,
	} {
		if !transientRegistryNetworkPattern.MatchString(message) {
			t.Fatalf("没有识别镜像仓库瞬时网络故障: %q", message)
		}
	}
	if transientRegistryNetworkPattern.MatchString("Dockerfile heredoc parse error: unexpected EOF") {
		t.Fatal("Dockerfile EOF 不得被误判为镜像仓库网络故障")
	}
	if !transientBuildKitSessionPattern.MatchString("rpc error: code = Unknown desc = no http response from session for zlvgh5j4tagjuedn00ippl8en") {
		t.Fatal("没有识别 BuildKit 构建上下文会话的临时故障")
	}
	if transientBuildKitSessionPattern.MatchString("Dockerfile parse error: unknown instruction") {
		t.Fatal("Dockerfile 语法错误不得被误判为 BuildKit 会话故障")
	}
}

func TestEDOLocalImageAndImageIDValidation(t *testing.T) {
	if !IsEDOLocalImage("edo.local/order-api:abcdef-12345678") {
		t.Fatal("合法的 EDO 本地镜像没有被识别")
	}
	if IsEDOLocalImage("registry.example.com/edo/order-api:latest") || IsEDOLocalImage("edo.local.invalid/order-api:latest") {
		t.Fatal("镜像仓库地址不应被识别为 EDO 本地镜像")
	}
	validID := "sha256:" + strings.Repeat("a", 64)
	if !IsValidImageID(validID) || IsValidImageID("sha256:"+strings.Repeat("g", 64)) || IsValidImageID("sha256:short") {
		t.Fatal("Docker 镜像 ID 校验结果错误")
	}
}

func TestExportImageByIDNeverFallsBackToMutableTag(t *testing.T) {
	sourceImageID := "sha256:" + strings.Repeat("b", 64)
	exporter := &recordingImageArchiveExporter{
		inspectID: sourceImageID,
		archive:   "fixed-image-archive",
	}
	archive, err := exportImageByID(context.Background(), exporter, sourceImageID)
	if err != nil {
		t.Fatalf("按固定 Image ID 导出失败: %v", err)
	}
	defer archive.Close()
	payload, err := io.ReadAll(archive)
	if err != nil || string(payload) != exporter.archive {
		t.Fatalf("镜像归档内容不正确: %q err=%v", payload, err)
	}
	if exporter.inspected != sourceImageID || len(exporter.saved) != 1 || exporter.saved[0] != sourceImageID {
		t.Fatalf("镜像导出重新使用了可变标签: inspected=%q saved=%v", exporter.inspected, exporter.saved)
	}
}

type recordingImageArchiveExporter struct {
	inspectID string
	archive   string
	inspected string
	saved     []string
}

func (f *recordingImageArchiveExporter) ImageInspect(
	_ context.Context,
	image string,
	_ ...client.ImageInspectOption,
) (client.ImageInspectResult, error) {
	f.inspected = image
	result := client.ImageInspectResult{}
	result.ID = f.inspectID
	return result, nil
}

func (f *recordingImageArchiveExporter) ImageSave(
	_ context.Context,
	images []string,
	_ ...client.ImageSaveOption,
) (client.ImageSaveResult, error) {
	f.saved = append([]string(nil), images...)
	return io.NopCloser(strings.NewReader(f.archive)), nil
}

func TestDockerBuildxArgumentsUseLocalDirectoryContext(t *testing.T) {
	arguments := dockerBuildxArguments("deploy/Dockerfile", "edo.local/app:commit", "default")
	for _, expected := range []string{"buildx", "build", "--load", "--file", "deploy/Dockerfile", "edo.local/app:commit"} {
		if !slices.Contains(arguments, expected) {
			t.Fatalf("Buildx 参数缺少 %q: %v", expected, arguments)
		}
	}
	if arguments[len(arguments)-1] != "." {
		t.Fatalf("构建上下文没有使用本地目录: %v", arguments)
	}
	if !slices.Contains(arguments, "default") {
		t.Fatalf("显式 Docker API 构建没有选择默认 Builder: %v", arguments)
	}

	local := dockerBuildxArguments("Dockerfile", "edo.local/app:local", "")
	if slices.Contains(local, "--builder") {
		t.Fatalf("本地构建不应覆盖当前 Docker Context/Builder: %v", local)
	}
}

func TestDockerBuildxArgumentsWithOptionsAreStable(t *testing.T) {
	arguments := dockerBuildxArgumentsWithOptions(
		"deploy/Dockerfile",
		"registry.example.com/team/app:commit",
		"default",
		BuildOptions{
			Pull:         true,
			CacheEnabled: true,
			TargetStage:  "runtime",
			Platform:     "linux/amd64",
			BuildArgs: map[string]string{
				"ZETA":  "last",
				"ALPHA": "first",
			},
			Labels: map[string]string{
				"edo.example/revision":           "abcdef",
				"org.opencontainers.image.title": "app",
			},
		},
	)
	expected := []string{
		"buildx", "build", "--progress", "plain", "--pull", "--load",
		"--builder", "default",
		"--file", "deploy/Dockerfile",
		"--target", "runtime",
		"--platform", "linux/amd64",
		"--build-arg", "ALPHA",
		"--build-arg", "ZETA",
		"--label", "edo.example/revision=abcdef",
		"--label", "org.opencontainers.image.title=app",
		"--tag", "registry.example.com/team/app:commit",
		".",
	}
	if !slices.Equal(arguments, expected) {
		t.Fatalf("Buildx 参数顺序不稳定:\n实际: %v\n期望: %v", arguments, expected)
	}
}

func TestDockerBuildxPushArgumentsCreateMultiPlatformManifest(t *testing.T) {
	arguments := dockerBuildxPushArgumentsWithOptions(
		"Dockerfile", "registry.example.com/team/app:commit", "default", "/tmp/metadata.json",
		BuildOptions{Pull: true, CacheEnabled: true, Platform: "linux/amd64,linux/arm64"},
	)
	for _, expected := range []string{"--pull", "--push", "--metadata-file", "/tmp/metadata.json", "--platform", "linux/amd64,linux/arm64"} {
		if !slices.Contains(arguments, expected) {
			t.Fatalf("多架构 Buildx 参数缺少 %q: %v", expected, arguments)
		}
	}
	if slices.Contains(arguments, "--load") {
		t.Fatalf("多架构镜像不能加载到单一 Docker daemon: %v", arguments)
	}
	digest := "sha256:" + strings.Repeat("a", 64)
	metadata := []byte(`{"containerimage.descriptor":{"digest":"` + digest + `"}}`)
	if actual := buildxMetadataDigest(metadata); actual != digest {
		t.Fatalf("未从 Buildx 元数据读取多架构摘要: %q", actual)
	}
}

func TestNormalizeBuildPlatformsOnlyAcceptsDetectedArchitectures(t *testing.T) {
	canonical, platforms, err := NormalizeBuildPlatforms("linux/arm64, linux/amd64,linux/arm64")
	if err != nil || canonical != "linux/amd64,linux/arm64" || !slices.Equal(platforms, []string{"linux/amd64", "linux/arm64"}) {
		t.Fatalf("构建平台没有规范化: canonical=%q platforms=%v err=%v", canonical, platforms, err)
	}
	if _, _, err := NormalizeBuildPlatforms("linux/386"); err == nil {
		t.Fatal("不受支持的构建架构未被拒绝")
	}
}

func TestDockerBuildxArgumentsCanDisablePullAndLocalCache(t *testing.T) {
	arguments := dockerBuildxArgumentsWithOptions(
		"Dockerfile",
		"edo.local/app:commit",
		"",
		BuildOptions{BuildArgs: map[string]string{"VERSION": "1.2.3"}},
	)
	for _, unexpected := range []string{"--pull", "--cache-from", "BUILDKIT_INLINE_CACHE=1", "edo-cache"} {
		if slices.Contains(arguments, unexpected) {
			t.Fatalf("禁用拉取或缓存后仍包含 %q: %v", unexpected, arguments)
		}
	}
	if !slices.Contains(arguments, "--no-cache") {
		t.Fatalf("禁用本地缓存后没有传递 --no-cache: %v", arguments)
	}
	if !slices.Contains(arguments, "VERSION") || slices.Contains(arguments, "VERSION=1.2.3") {
		t.Fatalf("禁用缓存不应丢弃用户构建参数: %v", arguments)
	}
}

func TestDockerBuildArgsStayOutOfProcessArguments(t *testing.T) {
	arguments := dockerBuildxArgumentsWithOptions(
		"Dockerfile", "edo.local/app:commit", "",
		BuildOptions{BuildArgs: map[string]string{"API_TOKEN": "super-secret-value"}},
	)
	if slices.Contains(arguments, "API_TOKEN=super-secret-value") || !slices.Contains(arguments, "API_TOKEN") {
		t.Fatalf("构建参数值不应进入进程参数: %v", arguments)
	}
	environment := environmentValues(dockerBuildEnvironment("", "", "/tmp/edo-build-config", map[string]string{
		"API_TOKEN": "super-secret-value",
	}))
	if environment["API_TOKEN"] != "super-secret-value" {
		t.Fatalf("构建参数没有通过子进程环境传给 Docker CLI: %+v", environment)
	}
}

func TestDockerBuildArgsRejectRuntimeControlVariables(t *testing.T) {
	for _, name := range []string{"DOCKER_CONFIG", "docker_host", "BUILDX_BUILDER", "BUILDKIT_HOST", "PATH", "HOME"} {
		if ValidBuildArgs(map[string]string{name: "attacker-controlled"}) {
			t.Fatalf("Docker 客户端控制变量不应作为普通构建参数传入: %s", name)
		}
	}
	if !ValidBuildArgs(map[string]string{"APP_VERSION": "1.2.3"}) {
		t.Fatal("普通 Docker 构建参数被错误拒绝")
	}
}

func TestDockerBuildxArgumentsDefaultToLocalCacheOnly(t *testing.T) {
	arguments := dockerBuildxArguments(
		"Dockerfile",
		"registry.example.com/team/app:commit",
		"",
	)
	for _, expected := range []string{"--tag", "registry.example.com/team/app:commit"} {
		if !slices.Contains(arguments, expected) {
			t.Fatalf("默认构建行为缺少 %q: %v", expected, arguments)
		}
	}
	for _, unexpected := range []string{"--pull", "--no-cache", "--cache-from", "BUILDKIT_INLINE_CACHE=1", "edo-cache"} {
		if slices.Contains(arguments, unexpected) {
			t.Fatalf("默认本地缓存构建不应包含 %q: %v", unexpected, arguments)
		}
	}
}

func TestWriteDockerCLIConfigProtectsRegistryCredential(t *testing.T) {
	directory, err := writeDockerCLIConfig(RegistryAuth{
		ServerAddress: "https://registry.example.com", Host: "registry.example.com",
		Username: "builder", Credential: "private-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	path := filepath.Join(directory, "config.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("Docker 临时认证配置权限不安全: %o", info.Mode().Perm())
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "private-token") || !strings.Contains(string(payload), `"auths"`) {
		t.Fatalf("Docker 临时认证配置格式不正确: %s", payload)
	}
}

func TestDockerBuildEnvironmentSelectsLocalOrConfiguredRuntime(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///host/docker.sock")
	t.Setenv("DOCKER_CONTEXT", "desktop-linux")
	t.Setenv("DOCKER_CONFIG", "/host/docker-config")
	t.Setenv("DOCKER_TLS_VERIFY", "1")
	t.Setenv("DOCKER_CERT_PATH", "/host/docker-certs")

	local := environmentValues(dockerBuildEnvironment("", "", "/tmp/edo-local-docker-config"))
	if local["DOCKER_HOST"] != "unix:///host/docker.sock" || local["DOCKER_CONTEXT"] != "desktop-linux" ||
		local["DOCKER_CONFIG"] != "/tmp/edo-local-docker-config" || local["DOCKER_TLS_VERIFY"] != "1" ||
		local["DOCKER_CERT_PATH"] != "/host/docker-certs" {
		t.Fatalf("本地构建没有隔离 Docker 认证配置: %+v", local)
	}

	container := environmentValues(dockerBuildEnvironment(
		"tcp://docker-builder:2376", "/certs/client", "/tmp/edo-docker-config",
	))
	if container["DOCKER_HOST"] != "tcp://docker-builder:2376" || container["DOCKER_CONFIG"] != "/tmp/edo-docker-config" ||
		container["DOCKER_TLS_VERIFY"] != "1" || container["DOCKER_CERT_PATH"] != "/certs/client" {
		t.Fatalf("容器构建没有使用显式 DinD: %+v", container)
	}
	if _, exists := container["DOCKER_CONTEXT"]; exists {
		t.Fatalf("显式 DinD 不应继承宿主机 Docker Context: %+v", container)
	}
	if container["DOCKER_BUILDKIT"] != "1" {
		t.Fatalf("构建必须启用 BuildKit: %+v", container)
	}
}

func TestDockerBuildEnvironmentExcludesInheritedRegistryAuthentication(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.qa.invalid:3128")
	for _, target := range []struct{ name, host string }{{name: "local"}, {name: "configured", host: "tcp://builder.qa.invalid:2376"}} {
		for _, source := range []string{"inherited", "uppercase_override", "lowercase_override"} {
			t.Run(target.name+"/"+source, func(t *testing.T) {
				t.Setenv("DOCKER_AUTH_CONFIG", "")
				if err := os.Unsetenv("DOCKER_AUTH_CONFIG"); err != nil {
					t.Fatal(err)
				}
				configured := map[string]string{"APP_VERSION": "qa-version"}
				switch source {
				case "inherited":
					t.Setenv("DOCKER_AUTH_CONFIG", `{"auths":{"qa.invalid":{"auth":"cWE6Zml4dHVyZQ=="}}}`)
				case "uppercase_override":
					configured["DOCKER_AUTH_CONFIG"] = "synthetic-override"
				case "lowercase_override":
					configured["docker_auth_config"] = "synthetic-lowercase-override"
				}
				inputCount := len(configured)
				environment := environmentValues(dockerBuildEnvironment(target.host, "/qa/client", "/qa/config", configured))
				for key := range environment {
					if strings.EqualFold(key, "DOCKER_AUTH_CONFIG") {
						t.Fatal("构建子进程不得继承或重新注入 Docker 环境认证配置")
					}
				}
				if environment["HTTPS_PROXY"] != "http://proxy.qa.invalid:3128" || environment["DOCKER_CONFIG"] != "/qa/config" || environment["DOCKER_BUILDKIT"] != "1" {
					t.Fatal("隔离认证不应改变代理和独立构建配置")
				}
				if target.host != "" && (environment["DOCKER_HOST"] != target.host || environment["DOCKER_TLS_VERIFY"] != "1" || environment["DOCKER_CERT_PATH"] != "/qa/client") {
					t.Fatal("隔离认证不应改变显式构建运行时或 TLS 配置")
				}
				if environment["APP_VERSION"] != "qa-version" || len(configured) != inputCount {
					t.Fatal("隔离认证不应丢失正常构建参数或修改调用者参数")
				}
			})
		}
	}
}

func TestAnonymousDockerCLIConfigContainsOnlyEmptyTargetAuthentication(t *testing.T) {
	for _, test := range []struct {
		name     string
		registry RegistryAuth
		keys     []string
	}{
		{name: "docker_hub", keys: []string{"https://index.docker.io/v1/"}},
		{name: "target_host", registry: RegistryAuth{Host: "qa.invalid"}, keys: []string{"qa.invalid"}},
		{name: "target_aliases", registry: RegistryAuth{ServerAddress: " https://qa.invalid ", Host: " qa.invalid "}, keys: []string{"https://qa.invalid", "qa.invalid"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory, err := writeDockerCLIConfig(test.registry)
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(directory)
			payload, err := os.ReadFile(filepath.Join(directory, "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			var configuration struct {
				Auths            map[string]map[string]string `json:"auths"`
				CredentialsStore string                       `json:"credsStore"`
				Helpers          map[string]string            `json:"credHelpers"`
			}
			if err := json.Unmarshal(payload, &configuration); err != nil {
				t.Fatal(err)
			}
			if len(configuration.Auths) != len(test.keys) || configuration.CredentialsStore != "" || len(configuration.Helpers) != 0 {
				t.Fatal("匿名配置必须显式声明空目标认证且不得使用凭据助手")
			}
			for _, key := range test.keys {
				entry, exists := configuration.Auths[key]
				if !exists || len(entry) != 0 {
					t.Fatal("匿名目标认证必须存在且不含凭据")
				}
			}
		})
	}
}

func TestExplicitDockerCLIConfigKeepsOnlyCurrentRegistryAuthentication(t *testing.T) {
	for _, username := range []string{"qa-user", ""} {
		directory, err := writeDockerCLIConfig(RegistryAuth{
			ServerAddress: "https://qa.invalid", Host: "qa.invalid", Username: username, Credential: "synthetic-fixture",
		})
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(directory)
		payload, err := os.ReadFile(filepath.Join(directory, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var configuration struct {
			Auths map[string]map[string]string `json:"auths"`
		}
		if err := json.Unmarshal(payload, &configuration); err != nil {
			t.Fatal(err)
		}
		if len(configuration.Auths) != 2 {
			t.Fatal("私库构建必须只保留本次仓库的两个准确认证别名")
		}
		for _, key := range []string{"https://qa.invalid", "qa.invalid"} {
			entry := configuration.Auths[key]
			if len(entry) != 1 {
				t.Fatal("私库认证内容缺失或出现额外字段")
			}
			if username == "" {
				if entry["identitytoken"] != "synthetic-fixture" {
					t.Fatal("本次私库身份令牌未保留")
				}
			} else if entry["auth"] != base64.StdEncoding.EncodeToString([]byte(username+":synthetic-fixture")) {
				t.Fatal("本次私库用户名认证未保留")
			}
		}
	}
}

func TestDockerCLIAuthenticationIsolationWithControlledHelpers(t *testing.T) {
	cli := os.Getenv("EDO_TEST_DOCKER_CLI")
	if cli == "" {
		t.Skip("未指定隔离验证使用的官方 Docker CLI 绝对路径")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("隔离验证必须显式指定官方 Docker CLI 绝对路径")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// PATH 仅包含本测试助手，不可回退到宿主机钥匙串；只记录动作，不保存标准输入。
	helper := []byte("#!/bin/sh\ncase \"$1\" in\n  erase|store|get|list)\n    printf '%s\\n' \"$1\" >> \"$EDO_TEST_HELPER_COUNTER\"\n    case \"$1\" in get) printf '{\"Username\":\"\",\"Secret\":\"\"}\\n';; list) printf '{}\\n';; esac\n    exit 0;;\n  *) exit 2;;\nesac\n")
	for _, name := range []string{"docker-credential-osxkeychain", "docker-credential-pass", "docker-credential-secretservice"} {
		if err := os.WriteFile(filepath.Join(bin, name), helper, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "pass"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		registry RegistryAuth
	}{
		{name: "anonymous_hub"},
		{name: "anonymous_target", registry: RegistryAuth{Host: "qa.invalid"}},
		{name: "explicit_target", registry: RegistryAuth{ServerAddress: "https://qa.invalid", Host: "qa.invalid", Username: "qa", Credential: "synthetic-fixture"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory, err := writeDockerCLIConfig(test.registry)
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(directory)
			counter := filepath.Join(t.TempDir(), "actions")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, cli, "--config", directory, "logout", "qa.invalid")
			command.Env = []string{
				"PATH=" + bin,
				"DOCKER_CONFIG=" + directory,
				"DOCKER_HOST=unix://" + filepath.Join(root, "no-daemon.sock"),
				"DOCKER_CONTEXT=default",
				"EDO_TEST_HELPER_COUNTER=" + counter,
			}
			// logout 的明确目标只操作私有配置，不建立 daemon 或 Registry 连接。
			if err := command.Run(); err != nil {
				t.Fatalf("受控 Docker CLI 本地认证验证失败：%v", err)
			}
			if _, err := os.Stat(counter); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("独立构建认证配置仍调用了平台默认凭据助手")
			}
		})
	}
}

func TestAnonymousDockerConfigDoesNotInheritCredentials(t *testing.T) {
	directory, err := writeDockerCLIConfig(RegistryAuth{})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	payload, err := os.ReadFile(filepath.Join(directory, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "private-token") || strings.Contains(string(payload), "/host/docker-config") {
		t.Fatalf("匿名构建配置继承了宿主机凭据: %s", payload)
	}
}

func TestDockerCLIConfigKeepsExplicitPluginDirectoryWithoutCredentials(t *testing.T) {
	configured := t.TempDir()
	plugins := filepath.Join(configured, "cli-plugins")
	if err := os.Mkdir(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	// 原配置故意不符合 JSON，插件发现不得读取其中的认证或配置内容。
	privateConfig := []byte(`synthetic-private-auth; credsStore=private-helper; cliPluginsExtraDirs=/private-untrusted-plugin`)
	if err := os.WriteFile(filepath.Join(configured, "config.json"), privateConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", configured)

	directory, err := writeDockerCLIConfig(RegistryAuth{})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(directory)
	payload, err := os.ReadFile(filepath.Join(directory, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var configuration struct {
		Auths               map[string]json.RawMessage `json:"auths"`
		CLIPluginsExtraDirs []string                   `json:"cliPluginsExtraDirs"`
	}
	if err := json.Unmarshal(payload, &configuration); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(configuration.CLIPluginsExtraDirs, plugins) {
		t.Fatal("独立认证配置丢失显式 Docker 配置中的插件目录")
	}
	if len(configuration.Auths) != 1 || string(configuration.Auths["https://index.docker.io/v1/"]) != "{}" || strings.Contains(string(payload), "synthetic-private-auth") ||
		strings.Contains(string(payload), "private-helper") || strings.Contains(string(payload), "private-untrusted-plugin") {
		t.Fatal("独立认证配置继承了原配置内容")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(payload, &keys); err != nil {
		t.Fatal(err)
	}
	for key := range keys {
		if key != "auths" && key != "cliPluginsExtraDirs" {
			t.Fatalf("独立认证配置包含意外字段：%s", key)
		}
	}
}

func TestDockerCLIPluginDirectoriesIgnoreUnavailableExplicitConfig(t *testing.T) {
	for _, name := range []string{"unset", "empty", "missing", "config_file", "plugins_file"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			configured := filepath.Join(root, "docker-config")
			t.Setenv("DOCKER_CONFIG", configured)
			switch name {
			case "unset":
				if err := os.Unsetenv("DOCKER_CONFIG"); err != nil {
					t.Fatal(err)
				}
			case "empty":
				t.Setenv("DOCKER_CONFIG", "")
			case "config_file":
				if err := os.WriteFile(configured, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			case "plugins_file":
				if err := os.Mkdir(configured, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(configured, "cli-plugins"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			directories := dockerCLIPluginDirectories()
			if slices.Contains(directories, filepath.Join(configured, "cli-plugins")) ||
				slices.Contains(directories, "cli-plugins") {
				t.Fatal("空配置或不可用插件路径不应进入临时认证配置")
			}
		})
	}
}

func TestDockerCLIPluginDirectoriesResolveRelativeExplicitConfig(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	plugins := filepath.Join(root, "docker-config", "cli-plugins")
	if err := os.MkdirAll(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", "docker-config")
	if !slices.Contains(dockerCLIPluginDirectories(), plugins) {
		t.Fatal("相对插件路径必须在切换构建工作目录前固定为绝对路径")
	}
}

func TestDockerCLIPluginDirectoriesDeduplicateExplicitAndExecutablePath(t *testing.T) {
	configured := t.TempDir()
	plugins := filepath.Join(configured, "cli-plugins")
	if err := os.Mkdir(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configured, "docker"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", configured)
	t.Setenv("PATH", configured)
	count := 0
	for _, directory := range dockerCLIPluginDirectories() {
		if directory == plugins {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("同一显式插件目录应只保留一次，实际为 %d", count)
	}
}

func environmentValues(values []string) map[string]string {
	result := make(map[string]string, len(values))
	for _, value := range values {
		name, content, found := strings.Cut(value, "=")
		if found {
			result[name] = content
		}
	}
	return result
}

func TestTailBufferKeepsLatestBuildDiagnostic(t *testing.T) {
	buffer := &tailBuffer{limit: 12}
	_, _ = buffer.Write([]byte("old-output\n"))
	_, _ = buffer.Write([]byte("final-error"))
	if buffer.String() != "\nfinal-error" {
		t.Fatalf("没有保留最新构建诊断: %q", buffer.String())
	}
}
