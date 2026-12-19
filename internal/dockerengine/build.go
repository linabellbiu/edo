package dockerengine

import (
	"archive/tar"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	containerderrdefs "github.com/containerd/errdefs"
	distributionreference "github.com/distribution/reference"
	registrytypes "github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"
	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

const maximumBuildContextSize int64 = 1024 * 1024 * 1024

var ErrMultiPlatformRegistryRequired = errors.New("多架构镜像必须推送到镜像仓库")

type buildExecutionError struct {
	cause     error
	retryable bool
}

func (e *buildExecutionError) Error() string { return e.cause.Error() }
func (e *buildExecutionError) Unwrap() error { return e.cause }

// IsRetryableBuildError 判断 Docker/BuildKit 错误是否允许重试。
// 业务层不解析错误文案，Dockerfile 或参数错误仍会立即终止。
func IsRetryableBuildError(err error) bool {
	var buildError *buildExecutionError
	if errors.As(err, &buildError) {
		return buildError.retryable
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		containerderrdefs.IsUnavailable(err) || containerderrdefs.IsResourceExhausted(err) ||
		containerderrdefs.IsDeadlineExceeded(err) || containerderrdefs.IsAborted(err) {
		return true
	}
	var networkError net.Error
	return errors.As(err, &networkError) && (networkError.Timeout() || networkError.Temporary())
}

var transientRegistryStatusPattern = regexp.MustCompile(`(?i)(?:http(?:/\d(?:\.\d)?)?|status(?:\s+code)?|response)[^\r\n]{0,80}\b(?:429|5\d\d)\b|\b(?:429|5\d\d)\b[^\r\n]{0,80}(?:too many requests|internal server error|bad gateway|service unavailable|gateway timeout)`)
var transientRegistryNetworkPattern = regexp.MustCompile(`(?i)(?:failed to (?:do request|fetch(?: anonymous)? token|authorize)|(?:head|get|put|post) "https?://)[^\r\n]{0,512}(?:\bEOF\b|TLS handshake timeout|i/o timeout|connection reset by peer|connection refused|temporary failure in name resolution|no such host|context deadline exceeded)`)
var transientBuildKitSessionPattern = regexp.MustCompile(`(?i)\bno http response from session\b`)
var dockerBuildArgNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type RegistryAuth struct {
	ServerAddress string
	Host          string
	Username      string
	Credential    string
}

type BuildOptions struct {
	Pull         bool
	CacheEnabled bool
	TargetStage  string
	Platform     string
	BuildArgs    map[string]string
	Secrets      map[string]string
	Labels       map[string]string
}

// BuiltImage 保存构建结果的镜像 ID、摘要和大小。
// 多架构镜像直接推送到仓库时，本地运行时没有完整镜像，因此 SizeBytes 可能为 0。
type BuiltImage struct {
	ImageID   string
	ImageRef  string
	SizeBytes int64
}

func (s *Service) BuildAndPush(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	registry RegistryAuth,
	timeout time.Duration,
	output io.Writer,
) (string, error) {
	return s.BuildAndPushWithOptions(
		ctx, contextDirectory, dockerfile, image, registry,
		defaultBuildOptions(), timeout, output,
	)
}

// BuildAndPushWithOptions 在当前构建运行时中按指定选项构建镜像并推送到镜像仓库。
func (s *Service) BuildAndPushWithOptions(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	registry RegistryAuth,
	options BuildOptions,
	timeout time.Duration,
	output io.Writer,
) (string, error) {
	result, err := s.buildAndPushWithOptions(
		ctx, contextDirectory, dockerfile, image, registry, options, timeout, output,
	)
	return result.ImageRef, err
}

// BuildAndPushArtifactWithOptions 构建并推送镜像，同时返回制品登记需要的摘要和大小。
func (s *Service) BuildAndPushArtifactWithOptions(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	registry RegistryAuth,
	options BuildOptions,
	timeout time.Duration,
	output io.Writer,
) (BuiltImage, error) {
	return s.buildAndPushWithOptions(
		ctx, contextDirectory, dockerfile, image, registry, options, timeout, output,
	)
}

func (s *Service) buildAndPushWithOptions(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	registry RegistryAuth,
	options BuildOptions,
	timeout time.Duration,
	output io.Writer,
) (BuiltImage, error) {
	platform, platforms, err := NormalizeBuildPlatforms(options.Platform)
	if err != nil {
		return BuiltImage{}, err
	}
	options.Platform = platform
	buildContext, err := validateBuildContextDirectory(contextDirectory, dockerfile)
	if err != nil {
		return BuiltImage{}, err
	}
	buildContextTimeout, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if len(platforms) > 1 {
		imageRef, err := s.runBuildxPush(buildContextTimeout, buildContext, dockerfile, image, registry, options, output)
		return BuiltImage{ImageRef: imageRef}, err
	}
	// 推送会持续读取进度流，总时限由构建上下文控制，不能被普通 HTTP 请求超时截断。
	apiClient, err := s.builderExecutionClient()
	if err != nil {
		return BuiltImage{}, err
	}
	defer apiClient.Close()
	authConfig := registryAuthConfig(registry)
	encodedAuth, err := encodeRegistryAuth(authConfig)
	if err != nil {
		return BuiltImage{}, err
	}
	if err := s.runBuildx(buildContextTimeout, buildContext, dockerfile, image, registry, options, output); err != nil {
		return BuiltImage{}, err
	}

	// Dockerfile 可能在最后一阶段固定了其他平台。推送前核验实际产物，不能用构建机架构替代目标。
	var verifiedID string
	if options.Platform != "" {
		local, err := apiClient.ImageInspect(buildContextTimeout, image)
		if err != nil {
			return BuiltImage{}, fmt.Errorf("核对待推送镜像平台失败: %w", err)
		}
		if !IsValidImageID(local.ID) || local.Os+"/"+local.Architecture != options.Platform {
			return BuiltImage{}, errors.New("Docker 构建结果与目标平台不一致，已取消推送")
		}
		verifiedID = local.ID
	}
	push, err := apiClient.ImagePush(buildContextTimeout, image, client.ImagePushOptions{RegistryAuth: encodedAuth})
	if err != nil {
		return BuiltImage{}, fmt.Errorf("提交 Docker 镜像推送失败: %w", err)
	}
	if err := waitImageTransfer(buildContextTimeout, push, output); err != nil {
		return BuiltImage{}, fmt.Errorf("等待 Docker 镜像推送完成失败: %w", err)
	}
	inspect, err := apiClient.ImageInspect(buildContextTimeout, image)
	if err != nil {
		return BuiltImage{}, fmt.Errorf("读取已推送镜像摘要失败: %w", err)
	}
	if verifiedID != "" && inspect.ID != verifiedID {
		return BuiltImage{}, errors.New("推送期间镜像已变化，无法确认本次构建产物")
	}
	digest := matchingRepoDigest(image, inspect.RepoDigests)
	if digest == "" {
		return BuiltImage{}, errors.New("镜像仓库没有返回可验证的镜像摘要")
	}
	return BuiltImage{
		ImageID:   inspect.ID,
		ImageRef:  digest,
		SizeBytes: nonNegativeImageSize(inspect.Size),
	}, nil
}

func matchingRepoDigest(image string, repoDigests []string) string {
	expected, err := distributionreference.ParseNormalizedNamed(strings.TrimSpace(image))
	if err != nil {
		return ""
	}
	expectedRepository := distributionreference.TrimNamed(expected).String()
	for _, value := range repoDigests {
		candidate, err := distributionreference.ParseNormalizedNamed(strings.TrimSpace(value))
		if err != nil || distributionreference.TrimNamed(candidate).String() != expectedRepository {
			continue
		}
		digested, ok := candidate.(distributionreference.Digested)
		if ok && digested.Digest().Algorithm() == "sha256" {
			return value
		}
	}
	return ""
}

// BuildLocal 在当前构建运行时中构建镜像，并返回内容寻址的镜像 ID。
func (s *Service) BuildLocal(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	timeout time.Duration,
	output io.Writer,
) (string, error) {
	return s.BuildLocalWithOptions(
		ctx, contextDirectory, dockerfile, image,
		defaultBuildOptions(), timeout, output,
	)
}

// BuildLocalWithOptions 在当前构建运行时中按指定选项构建镜像，并返回内容寻址的镜像 ID。
func (s *Service) BuildLocalWithOptions(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	options BuildOptions,
	timeout time.Duration,
	output io.Writer,
) (string, error) {
	result, err := s.buildLocalWithOptions(ctx, contextDirectory, dockerfile, image, options, timeout, output)
	return result.ImageID, err
}

// BuildLocalArtifactWithOptions 构建本地镜像，同时返回制品登记需要的镜像 ID 和大小。
func (s *Service) BuildLocalArtifactWithOptions(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	options BuildOptions,
	timeout time.Duration,
	output io.Writer,
) (BuiltImage, error) {
	return s.buildLocalWithOptions(ctx, contextDirectory, dockerfile, image, options, timeout, output)
}

func (s *Service) buildLocalWithOptions(
	ctx context.Context,
	contextDirectory, dockerfile, image string,
	options BuildOptions,
	timeout time.Duration,
	output io.Writer,
) (BuiltImage, error) {
	if !IsEDOLocalImage(image) {
		return BuiltImage{}, errors.New("本地构建镜像名称无效")
	}
	platform, platforms, err := NormalizeBuildPlatforms(options.Platform)
	if err != nil {
		return BuiltImage{}, err
	}
	if len(platforms) > 1 {
		return BuiltImage{}, ErrMultiPlatformRegistryRequired
	}
	options.Platform = platform
	apiClient, err := s.BuilderClient()
	if err != nil {
		return BuiltImage{}, err
	}
	defer apiClient.Close()
	buildContext, err := validateBuildContextDirectory(contextDirectory, dockerfile)
	if err != nil {
		return BuiltImage{}, err
	}

	buildContextTimeout, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := s.runBuildx(buildContextTimeout, buildContext, dockerfile, image, RegistryAuth{}, options, output); err != nil {
		return BuiltImage{}, err
	}
	inspect, err := apiClient.ImageInspect(buildContextTimeout, image)
	if err != nil {
		return BuiltImage{}, fmt.Errorf("读取本地构建镜像失败: %w", err)
	}
	if !IsValidImageID(inspect.ID) {
		return BuiltImage{}, errors.New("Docker 没有返回可验证的本地镜像 ID")
	}
	return BuiltImage{
		ImageID:   inspect.ID,
		ImageRef:  image,
		SizeBytes: nonNegativeImageSize(inspect.Size),
	}, nil
}

func nonNegativeImageSize(size int64) int64 {
	if size < 0 {
		return 0
	}
	return size
}

// TransferImageToSSH 将构建运行时中的镜像以 docker save 流传给目标 SSH 主机的 docker load。
// 导出前校验源镜像 ID，加载后返回目标 Docker daemon 分配的镜像 ID，供部署前再次校验。
// 不同 Docker 版本可能会规范化镜像配置中的空字段，因此两端镜像 ID 不保证相同。
func (s *Service) TransferImageToSSH(
	ctx context.Context,
	endpointID, image, sourceImageID string,
	timeout time.Duration,
) (string, error) {
	if !IsEDOLocalImage(image) || !IsValidImageID(sourceImageID) {
		return "", errors.New("待传输的本地 Docker 镜像无效")
	}
	apiClient, err := s.BuilderClient()
	if err != nil {
		return "", err
	}
	defer apiClient.Close()
	transferContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	archive, err := exportImageByID(transferContext, apiClient, sourceImageID)
	if err != nil {
		return "", err
	}
	defer archive.Close()
	targetImageID, err := s.loadImageToSSH(transferContext, endpointID, image, archive)
	if err != nil {
		return "", err
	}
	return targetImageID, nil
}

type imageArchiveExporter interface {
	ImageInspect(context.Context, string, ...client.ImageInspectOption) (client.ImageInspectResult, error)
	ImageSave(context.Context, []string, ...client.ImageSaveOption) (client.ImageSaveResult, error)
}

// exportImageByID 只按构建完成时固定的内容寻址 ID 导出。若先校验标签再按标签
// ImageSave，标签可能在两次请求间被替换，最终传输的就不是流水线登记的镜像。
func exportImageByID(ctx context.Context, exporter imageArchiveExporter, sourceImageID string) (client.ImageSaveResult, error) {
	if exporter == nil || !IsValidImageID(sourceImageID) {
		return nil, errors.New("待传输的本地 Docker 镜像无效")
	}
	inspect, err := exporter.ImageInspect(ctx, sourceImageID)
	if err != nil {
		return nil, fmt.Errorf("读取待传输的本地 Docker 镜像失败: %w", err)
	}
	if inspect.ID != sourceImageID {
		return nil, errors.New("待传输的本地 Docker 镜像身份校验失败")
	}
	archive, err := exporter.ImageSave(ctx, []string{sourceImageID})
	if err != nil {
		return nil, fmt.Errorf("从 Docker 构建运行时导出镜像失败: %w", err)
	}
	return archive, nil
}

// IsEDOLocalImage 判断镜像是否属于本地 Docker 或 Docker SSH 目标保存的本地命名空间。
func IsEDOLocalImage(value string) bool {
	named, err := distributionreference.ParseNormalizedNamed(strings.TrimSpace(value))
	return err == nil && distributionreference.Domain(named) == "edo.local"
}

// IsValidImageID 校验 Docker 返回的内容寻址镜像 ID，防止只凭可变标签发布。
func IsValidImageID(value string) bool {
	if len(value) != len("sha256:")+64 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	for _, character := range strings.TrimPrefix(value, "sha256:") {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}

func registryAuthConfig(input RegistryAuth) registrytypes.AuthConfig {
	result := registrytypes.AuthConfig{Username: input.Username, ServerAddress: input.ServerAddress}
	if input.Username == "" {
		result.IdentityToken = input.Credential
	} else {
		result.Password = input.Credential
	}
	return result
}

func encodeRegistryAuth(config registrytypes.AuthConfig) (string, error) {
	payload, err := json.Marshal(config)
	if err != nil {
		return "", fmt.Errorf("编码镜像仓库认证信息失败: %w", err)
	}
	return base64.URLEncoding.EncodeToString(payload), nil
}

func (s *Service) runBuildx(
	ctx context.Context,
	buildContext string,
	dockerfile string,
	image string,
	registry RegistryAuth,
	options BuildOptions,
	output io.Writer,
) error {
	builder := ""
	if strings.TrimSpace(s.config.DockerBuilderHost) != "" {
		builder = "default"
	}
	return s.runBuildxCommand(ctx, buildContext, registry, options,
		dockerBuildxArgumentsWithOptions(dockerfile, image, builder, options), output)
}

func (s *Service) runBuildxPush(
	ctx context.Context,
	buildContext string,
	dockerfile string,
	image string,
	registry RegistryAuth,
	options BuildOptions,
	output io.Writer,
) (string, error) {
	metadata, err := os.CreateTemp("", "edo-buildx-metadata-*.json")
	if err != nil {
		return "", fmt.Errorf("创建 Buildx 元数据文件失败: %w", err)
	}
	metadataPath := metadata.Name()
	if err := metadata.Close(); err != nil {
		_ = os.Remove(metadataPath)
		return "", fmt.Errorf("准备 Buildx 元数据文件失败: %w", err)
	}
	defer os.Remove(metadataPath)
	builder := ""
	if strings.TrimSpace(s.config.DockerBuilderHost) != "" {
		builder = "default"
	}
	arguments := dockerBuildxPushArgumentsWithOptions(dockerfile, image, builder, metadataPath, options)
	if err := s.runBuildxCommand(ctx, buildContext, registry, options, arguments, output); err != nil {
		return "", err
	}
	payload, err := os.ReadFile(metadataPath)
	if err != nil {
		return "", fmt.Errorf("读取 Buildx 镜像摘要失败: %w", err)
	}
	digest := buildxMetadataDigest(payload)
	if digest == "" {
		return "", errors.New("镜像仓库没有返回可验证的多架构镜像摘要")
	}
	named, err := distributionreference.ParseNormalizedNamed(strings.TrimSpace(image))
	if err != nil {
		return "", errors.New("多架构镜像名称无效")
	}
	return distributionreference.TrimNamed(named).String() + "@" + digest, nil
}

func (s *Service) runBuildxCommand(
	ctx context.Context,
	buildContext string,
	registry RegistryAuth,
	options BuildOptions,
	arguments []string,
	output io.Writer,
) error {
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("Docker CLI 未安装，无法执行 BuildKit 构建")
	}
	s.beginBuilderBuild()
	defer s.endBuilderBuild()
	if !ValidBuildArgs(options.BuildArgs) || !validBuildSecrets(options.Secrets) {
		return errors.New("Docker 构建参数无效或与构建运行时变量冲突")
	}
	// 每次构建都使用独立 Docker 配置。即使是本地或匿名构建，
	// 也不得继承 EDO 进程所在账户的镜像仓库凭据。
	configDirectory, err := writeDockerCLIConfig(registry)
	if err != nil {
		return err
	}
	defer os.RemoveAll(configDirectory)

	// 每个任务都有独立检出目录、构建上下文、认证目录和不可重复镜像标签；
	// 这里不设置进程级锁，让 BuildKit 按 Worker 并发数并行调度构建。
	command := exec.CommandContext(ctx, "docker", arguments...)
	command.Dir = buildContext
	command.Env = dockerBuildEnvironment(
		s.config.DockerBuilderHost,
		s.config.DockerBuilderTLSCertPath,
		configDirectory,
		buildExecutionEnvironment(options),
	)
	diagnostic := &tailBuffer{limit: 16 * 1024}
	commandOutput := io.Writer(diagnostic)
	if output != nil {
		commandOutput = io.MultiWriter(diagnostic, output)
	}
	command.Stdout = commandOutput
	command.Stderr = commandOutput
	if err := command.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return &buildExecutionError{
				cause:     fmt.Errorf("Docker 镜像构建超时或被取消: %w", ctxErr),
				retryable: errors.Is(ctxErr, context.DeadlineExceeded),
			}
		}
		message := strings.TrimSpace(diagnostic.String())
		// 原始 BuildKit 输出已经写入受权限保护的流水线日志；错误值不得再次携带原始输出，
		// 否则统一错误日志可能把构建参数或仓库内容复制到系统日志。
		return &buildExecutionError{
			cause: fmt.Errorf("Docker 镜像构建失败: %w", err),
			retryable: transientRegistryStatusPattern.MatchString(message) ||
				transientRegistryNetworkPattern.MatchString(message) ||
				transientBuildKitSessionPattern.MatchString(message),
		}
	}
	return nil
}

// NormalizeBuildPlatforms 校验并规范化 Docker 支持的构建平台列表。
func NormalizeBuildPlatforms(value string) (string, []string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil, nil
	}
	seen := make(map[string]struct{}, 2)
	for _, candidate := range strings.Split(value, ",") {
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		if candidate != "linux/amd64" && candidate != "linux/arm64" {
			return "", nil, errors.New("Docker 构建目标平台无效")
		}
		seen[candidate] = struct{}{}
	}
	platforms := make([]string, 0, len(seen))
	for platform := range seen {
		platforms = append(platforms, platform)
	}
	sort.Strings(platforms)
	return strings.Join(platforms, ","), platforms, nil
}

func buildxMetadataDigest(payload []byte) string {
	var metadata map[string]json.RawMessage
	if json.Unmarshal(payload, &metadata) != nil {
		return ""
	}
	var digest string
	if raw := metadata["containerimage.digest"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &digest)
	}
	if digest == "" {
		var descriptor struct {
			Digest string `json:"digest"`
		}
		if raw := metadata["containerimage.descriptor"]; len(raw) > 0 {
			_ = json.Unmarshal(raw, &descriptor)
			digest = descriptor.Digest
		}
	}
	if !IsValidImageID(digest) {
		return ""
	}
	return digest
}

// ValidBuildArgs 拒绝会改写 Docker CLI/BuildKit 自身运行配置的参数名。
// 参数值通过子进程环境传递，避免出现在进程命令行中。
func ValidBuildArgs(values map[string]string) bool {
	for name, value := range values {
		upper := strings.ToUpper(name)
		if !dockerBuildArgNamePattern.MatchString(name) || len(value) > 16*1024 ||
			strings.HasPrefix(upper, "DOCKER_") || strings.HasPrefix(upper, "BUILDX_") ||
			strings.HasPrefix(upper, "BUILDKIT_") || upper == "HOME" || upper == "PATH" ||
			upper == "XDG_CONFIG_HOME" {
			return false
		}
	}
	return true
}

func dockerBuildxArguments(dockerfile, image, builder string) []string {
	return dockerBuildxArgumentsWithOptions(dockerfile, image, builder, defaultBuildOptions())
}

func dockerBuildxArgumentsWithOptions(
	dockerfile string,
	image, builder string,
	options BuildOptions,
) []string {
	arguments := []string{
		"buildx", "build", "--progress", "plain",
	}
	if options.Pull {
		arguments = append(arguments, "--pull")
	}
	if !options.CacheEnabled {
		arguments = append(arguments, "--no-cache")
	}
	arguments = append(arguments, "--load")
	if builder != "" {
		arguments = append(arguments, "--builder", builder)
	}
	arguments = append(arguments, "--file", filepath.ToSlash(dockerfile))
	if targetStage := strings.TrimSpace(options.TargetStage); targetStage != "" {
		arguments = append(arguments, "--target", targetStage)
	}
	if platform := strings.TrimSpace(options.Platform); platform != "" {
		arguments = append(arguments, "--platform", platform)
	}
	buildArgs := make(map[string]string, len(options.BuildArgs))
	for name, value := range options.BuildArgs {
		buildArgs[name] = value
	}
	arguments = appendBuildSecrets(arguments, options.Secrets)
	arguments = appendSortedBuildArgNames(arguments, buildArgs)
	arguments = appendSortedBuildValues(arguments, "--label", options.Labels)
	arguments = append(arguments, "--tag", image)
	return append(arguments, ".")
}

func dockerBuildxPushArgumentsWithOptions(
	dockerfile string,
	image, builder, metadataFile string,
	options BuildOptions,
) []string {
	arguments := []string{"buildx", "build", "--progress", "plain"}
	if options.Pull {
		arguments = append(arguments, "--pull")
	}
	if !options.CacheEnabled {
		arguments = append(arguments, "--no-cache")
	}
	arguments = append(arguments, "--push", "--metadata-file", metadataFile)
	if builder != "" {
		arguments = append(arguments, "--builder", builder)
	}
	arguments = append(arguments, "--file", filepath.ToSlash(dockerfile))
	if targetStage := strings.TrimSpace(options.TargetStage); targetStage != "" {
		arguments = append(arguments, "--target", targetStage)
	}
	if platform := strings.TrimSpace(options.Platform); platform != "" {
		arguments = append(arguments, "--platform", platform)
	}
	arguments = appendBuildSecrets(arguments, options.Secrets)
	arguments = appendSortedBuildArgNames(arguments, options.BuildArgs)
	arguments = appendSortedBuildValues(arguments, "--label", options.Labels)
	arguments = append(arguments, "--tag", image)
	return append(arguments, ".")
}

func defaultBuildOptions() BuildOptions {
	return BuildOptions{Pull: true, CacheEnabled: true}
}

func appendSortedBuildValues(arguments []string, flag string, values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		arguments = append(arguments, flag, key+"="+values[key])
	}
	return arguments
}

func appendSortedBuildArgNames(arguments []string, values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		arguments = append(arguments, "--build-arg", key)
	}
	return arguments
}

func dockerBuildEnvironment(host, tlsCertPath, configDirectory string, buildArgs ...map[string]string) []string {
	configured := map[string]string{}
	if len(buildArgs) > 0 {
		configured = buildArgs[0]
	}
	environment := make([]string, 0, len(os.Environ())+len(configured)+3)
	host = strings.TrimSpace(host)
	tlsCertPath = strings.TrimSpace(tlsCertPath)
	configDirectory = strings.TrimSpace(configDirectory)
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		if _, overridden := configured[name]; overridden {
			continue
		}
		switch strings.ToUpper(name) {
		case "DOCKER_BUILDKIT", "DOCKER_AUTH_CONFIG", "EDO_DOCKER_BUILDER_POOLS":
			continue
		case "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_TLS", "BUILDX_BUILDER", "BUILDKIT_HOST", "BUILDX_CONFIG":
			if host != "" {
				continue
			}
		case "DOCKER_CONFIG":
			if configDirectory != "" {
				continue
			}
		}
		environment = append(environment, value)
	}
	if host != "" {
		environment = append(environment, "DOCKER_HOST="+host)
		if tlsCertPath != "" {
			environment = append(environment, "DOCKER_TLS_VERIFY=1", "DOCKER_CERT_PATH="+tlsCertPath)
		}
	}
	if configDirectory != "" {
		environment = append(environment, "DOCKER_CONFIG="+configDirectory)
	}
	environment = append(environment, "DOCKER_BUILDKIT=1")
	keys := make([]string, 0, len(configured))
	for key := range configured {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.EqualFold(key, "DOCKER_AUTH_CONFIG") {
			continue
		}
		environment = append(environment, key+"="+configured[key])
	}
	return environment
}

func writeDockerCLIConfig(registry RegistryAuth) (string, error) {
	directory, err := os.MkdirTemp("", "edo-docker-config-*")
	if err != nil {
		return "", fmt.Errorf("创建 Docker 临时认证目录失败: %w", err)
	}
	removeDirectory := true
	defer func() {
		if removeDirectory {
			_ = os.RemoveAll(directory)
		}
	}()
	type authEntry struct {
		Auth          string `json:"auth,omitempty"`
		IdentityToken string `json:"identitytoken,omitempty"`
	}
	configuration := struct {
		Auths               map[string]authEntry `json:"auths,omitempty"`
		CLIPluginsExtraDirs []string             `json:"cliPluginsExtraDirs,omitempty"`
	}{
		Auths:               make(map[string]authEntry),
		CLIPluginsExtraDirs: dockerCLIPluginDirectories(),
	}
	entry := authEntry{}
	if registry.Credential != "" {
		if registry.Username == "" {
			entry.IdentityToken = registry.Credential
		} else {
			entry.Auth = base64.StdEncoding.EncodeToString([]byte(registry.Username + ":" + registry.Credential))
		}
	}
	for _, address := range []string{strings.TrimSpace(registry.ServerAddress), strings.TrimSpace(registry.Host)} {
		if address != "" {
			configuration.Auths[address] = entry
		}
	}
	// Docker CLI 的 ContainsAuth 在没有认证项时会自动探测平台凭据助手。
	// 显式保留空目标认证，无目标时使用 Docker Hub，避免匿名构建访问宿主机钥匙串。
	if len(configuration.Auths) == 0 {
		configuration.Auths["https://index.docker.io/v1/"] = authEntry{}
	}
	payload, err := json.Marshal(configuration)
	if err != nil {
		return "", fmt.Errorf("编码 Docker 临时认证配置失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "config.json"), payload, 0o600); err != nil {
		return "", fmt.Errorf("写入 Docker 临时认证配置失败: %w", err)
	}
	removeDirectory = false
	return directory, nil
}

func dockerCLIPluginDirectories() []string {
	candidates := []string{
		"/usr/local/libexec/docker/cli-plugins",
		"/usr/local/lib/docker/cli-plugins",
		"/usr/libexec/docker/cli-plugins",
		"/usr/lib/docker/cli-plugins",
	}
	// 独立认证目录只复用原配置的插件路径，不读取认证或凭据助手设置。
	if configured := os.Getenv("DOCKER_CONFIG"); configured != "" {
		if absolute, err := filepath.Abs(configured); err == nil {
			candidates = append([]string{filepath.Join(absolute, "cli-plugins")}, candidates...)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".docker", "cli-plugins"))
	}
	if executable, err := exec.LookPath("docker"); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(executable), "cli-plugins"))
	}
	result := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		candidate = filepath.Clean(candidate)
		if _, exists := seen[candidate]; exists {
			continue
		}
		if info, err := os.Stat(candidate); err != nil || !info.IsDir() {
			continue
		}
		seen[candidate] = struct{}{}
		result = append(result, candidate)
	}
	return result
}

type tailBuffer struct {
	mutex sync.Mutex
	data  []byte
	limit int
}

func (b *tailBuffer) Write(value []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.data = append(b.data, value...)
	if len(b.data) > b.limit {
		b.data = append([]byte(nil), b.data[len(b.data)-b.limit:]...)
	}
	return len(value), nil
}

func (b *tailBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return string(b.data)
}

func validateBuildContextDirectory(root, dockerfile string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("解析构建上下文失败: %w", err)
	}
	dockerfile = filepath.Clean(dockerfile)
	if filepath.IsAbs(dockerfile) || dockerfile == ".." || strings.HasPrefix(dockerfile, ".."+string(filepath.Separator)) {
		return "", errors.New("Dockerfile 必须位于构建上下文中")
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return "", errors.New("Docker 构建上下文目录不存在")
	}
	if info, err := os.Stat(filepath.Join(root, dockerfile)); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("构建上下文中找不到 Dockerfile")
	}
	return root, nil
}

func createBuildContext(root, dockerfile string) (*os.File, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("解析构建上下文失败: %w", err)
	}
	dockerfile = filepath.Clean(dockerfile)
	if filepath.IsAbs(dockerfile) || dockerfile == ".." || strings.HasPrefix(dockerfile, ".."+string(filepath.Separator)) {
		return nil, errors.New("Dockerfile 必须位于构建上下文中")
	}
	if info, err := os.Stat(filepath.Join(root, dockerfile)); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("构建上下文中找不到 Dockerfile")
	}
	matcher, err := dockerIgnoreMatcher(root)
	if err != nil {
		return nil, err
	}
	archive, err := os.CreateTemp("", "edo-build-context-*.tar")
	if err != nil {
		return nil, fmt.Errorf("创建临时构建上下文失败: %w", err)
	}
	removeArchive := true
	defer func() {
		if removeArchive {
			name := archive.Name()
			_ = archive.Close()
			_ = os.Remove(name)
		}
	}()
	writer := tar.NewWriter(archive)
	var totalSize int64
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		relative = filepath.ToSlash(relative)
		if relative == ".git" || strings.HasPrefix(relative, ".git/") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		mustInclude := relative == filepath.ToSlash(dockerfile) || relative == ".dockerignore"
		if !mustInclude && matcher != nil {
			ignored, err := matcher.MatchesOrParentMatches(relative)
			if err != nil {
				return err
			}
			if ignored {
				return nil
			}
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&(os.ModeSocket|os.ModeDevice|os.ModeNamedPipe) != 0 {
			return nil
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			link, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}
		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		header.Name = relative
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		totalSize += info.Size()
		if totalSize > maximumBuildContextSize {
			return errors.New("Docker 构建上下文超过 1 GiB 限制")
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if closeErr := writer.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, fmt.Errorf("打包 Docker 构建上下文失败: %w", err)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("读取 Docker 构建上下文失败: %w", err)
	}
	removeArchive = false
	return archive, nil
}

func dockerIgnoreMatcher(root string) (*patternmatcher.PatternMatcher, error) {
	file, err := os.Open(filepath.Join(root, ".dockerignore"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 .dockerignore 失败: %w", err)
	}
	defer file.Close()
	patterns, err := ignorefile.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("解析 .dockerignore 失败: %w", err)
	}
	matcher, err := patternmatcher.New(patterns)
	if err != nil {
		return nil, fmt.Errorf("解析 .dockerignore 规则失败: %w", err)
	}
	return matcher, nil
}

func validBuildSecrets(secrets map[string]string) bool {
	if len(secrets) > 100 {
		return false
	}
	for name, value := range secrets {
		if !dockerBuildArgNamePattern.MatchString(name) || len(value) > 65536 || strings.ContainsRune(value, '\x00') {
			return false
		}
	}
	return true
}
func appendBuildSecrets(arguments []string, secrets map[string]string) []string {
	keys := make([]string, 0, len(secrets))
	for key := range secrets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		arguments = append(arguments, "--secret", "id="+key+",env=EDO_BUILD_SECRET_"+key)
	}
	return arguments
}
func buildExecutionEnvironment(options BuildOptions) map[string]string {
	values := make(map[string]string, len(options.BuildArgs)+len(options.Secrets))
	for key, value := range options.BuildArgs {
		values[key] = value
	}
	for key, value := range options.Secrets {
		values["EDO_BUILD_SECRET_"+key] = value
	}
	return values
}

// MatchesAgentImage 核对回传的不可变镜像是否属于本次指定的仓库。
func MatchesAgentImage(image string, result BuiltImage) bool {
	return result.SizeBytes >= 0 && matchingRepoDigest(image, []string{result.ImageRef}) != ""
}
