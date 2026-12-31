package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/distribution/reference"
	"github.com/joho/godotenv"
	"go.yaml.in/yaml/v3"
)

type separationComposeService struct {
	PullPolicy string `yaml:"pull_policy"`
	Image      string `yaml:"image"`
	Platform   string `yaml:"platform"`
	Build      *struct {
		Context, Dockerfile, Target string
		Platforms                   []string
		Args                        map[string]string
	} `yaml:"build"`
	Environment map[string]string                     `yaml:"environment"`
	Command     []string                              `yaml:"command"`
	Ports       []string                              `yaml:"ports"`
	Volumes     []string                              `yaml:"volumes"`
	Networks    []string                              `yaml:"networks"`
	DependsOn   map[string]struct{ Condition string } `yaml:"depends_on"`
	ReadOnly    bool                                  `yaml:"read_only"`
	Init        bool                                  `yaml:"init"`
	User        string                                `yaml:"user"`
	SecurityOpt []string                              `yaml:"security_opt"`
	CapDrop     []string                              `yaml:"cap_drop"`
	CapAdd      []string                              `yaml:"cap_add"`
	Profiles    []string                              `yaml:"profiles"`
	NetworkMode string                                `yaml:"network_mode"`
	Privileged  bool                                  `yaml:"privileged"`
	Tmpfs       []string                              `yaml:"tmpfs"`
	Healthcheck struct{ Test []string }               `yaml:"healthcheck"`
}

func separationReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取分离部署配置失败: path=%s err=%v", path, err)
	}
	return string(data)
}

func separationComposeServices(t *testing.T, path string) map[string]separationComposeService {
	t.Helper()
	var config struct {
		Services map[string]separationComposeService
	}
	if err := yaml.Unmarshal([]byte(separationReadFile(t, path)), &config); err != nil {
		t.Fatalf("解析分离部署配置失败: path=%s err=%v", path, err)
	}
	return config.Services
}

func TestProductionComposeSeparatesWebAndAPI(t *testing.T) {
	services := separationComposeServices(t, "docker-compose.yml")
	for _, name := range []string{"bootstrap", "postgres", "api", "migrate", "web", "redis", "nats", "docker-builder"} {
		if _, ok := services[name]; !ok {
			t.Fatalf("默认部署缺少必要服务: %s", name)
		}
	}
	api, migrate, web, builder := services["api"], services["migrate"], services["web"], services["docker-builder"]
	if api.Image == "" || api.Image != migrate.Image || !slices.Equal(api.Command, []string{"server"}) || !slices.Equal(migrate.Command, []string{"migrate"}) {
		t.Fatal("迁移与单进程 API 必须使用同一后端镜像，不能另建 Worker")
	}
	const apiImage = "uswccr.ccs.tencentyun.com/easydevops/edo:api-latest"
	const webImage = "uswccr.ccs.tencentyun.com/easydevops/edo:web-latest"
	for name, want := range map[string]string{"api": apiImage, "migrate": apiImage, "web": webImage} {
		if got := services[name].Image; got != want {
			t.Errorf("%s 必须直接使用腾讯云发布镜像，实际为 %q，期望 %q", name, got, want)
		}
	}
	for name, service := range services {
		if service.Build != nil || service.PullPolicy == "never" {
			t.Errorf("默认部署必须允许拉取镜像且不依赖本地构建，服务 %s 的配置不符", name)
		}
		if name != "web" && len(service.Ports) != 0 {
			t.Errorf("默认部署只允许 Web 映射宿主机入口: service=%s ports=%v", name, service.Ports)
		}
	}
	if !slices.Equal(web.Ports, []string{"${EDO_HTTP_BIND:-0.0.0.0}:${EDO_HTTP_PORT:-8080}:8080"}) {
		t.Fatalf("Web 必须默认允许通过服务器 IP 访问，并支持配置监听地址: %v", web.Ports)
	}
	if _, ok := api.Environment["EDO_WEB_ROOT"]; ok || api.Environment["EDO_SERVER_ADDRESS"] != ":8080" {
		t.Fatal("正式 API 只保留内部 8080 入口，不再配置前端静态目录")
	}
	redis := services["redis"]
	if !slices.Contains(redis.Volumes, "./data/redis:/data") ||
		!strings.Contains(strings.Join(redis.Command, " "), "--appendonly yes --appendfsync everysec") {
		t.Fatal("默认部署的监控历史应通过宿主机目录保存，并启用按秒同步的 AOF")
	}
	for name, service := range services {
		project, exists := service.Environment["EDO_SYSTEM_METRICS_PROJECT"]
		if name == "api" && project != "${COMPOSE_PROJECT_NAME}" || name != "api" && exists {
			t.Fatalf("仅 API 应按实际 Compose 项目隔离监控历史: %s", name)
		}
	}
	for _, key := range []string{"EDO_LOG_FILE_ENABLED", "EDO_LOG_DIRECTORY", "EDO_LOG_MAX_FILE_SIZE_MB", "EDO_LOG_COMPRESS_AFTER_DAYS", "EDO_ARTIFACTS_MAX_BYTES", "EDO_GIT_DIRECTORY", "EDO_GIT_CACHE_DIRECTORY", "EDO_BUILD_DIRECTORY", "EDO_ARTIFACTS_DIRECTORY"} {
		if _, ok := api.Environment[key]; ok {
			t.Errorf("应用默认值须由后端提供，Compose 不重复配置 %s", key)
		}
	}
	for name, value := range map[string]string{
		"EDO_DATABASE_DRIVER":        "${EDO_COMPOSE_DATABASE_DRIVER:-postgres}",
		"EDO_DATABASE_DSN":           "${EDO_COMPOSE_DATABASE_DSN:-}",
		"EDO_REDIS_URL":              "${EDO_COMPOSE_REDIS_URL:-redis://redis:6379/0}",
		"EDO_NATS_URL":               "${EDO_COMPOSE_NATS_URL:-nats://nats:4222}",
		"EDO_SERVER_TRUSTED_PROXIES": "${EDO_COMPOSE_SERVER_TRUSTED_PROXIES:-}",
	} {
		if api.Environment[name] != value || migrate.Environment[name] != value {
			t.Errorf("前后端分离不得改变根 .env 的连接映射: %s", name)
		}
	}
	if api.Environment["EDO_SECRETS_KEY_FILE"] != "/app/data/bootstrap/secrets-key" || api.Environment["EDO_DATABASE_DSN_FILE"] != "/app/data/bootstrap/postgres-dsn" {
		t.Fatal("正式 Compose 必须读取持久化密钥与默认数据库连接，不允许临时密钥")
	}
	postgres := services["postgres"]
	if migrate.DependsOn["bootstrap"].Condition != "service_completed_successfully" || migrate.DependsOn["postgres"].Condition != "service_healthy" || postgres.DependsOn["bootstrap"].Condition != "service_completed_successfully" {
		t.Fatal("数据库与迁移必须等待初始化，迁移还需等待数据库健康")
	}
	if postgres.Environment["TZ"] != "Asia/Shanghai" || postgres.Environment["PGTZ"] != "Asia/Shanghai" || postgres.Environment["POSTGRES_PASSWORD_FILE"] != "/run/edo-postgres/password" || !slices.Contains(postgres.Command, "timezone=Asia/Shanghai") || !slices.Contains(postgres.Command, "log_timezone=Asia/Shanghai") {
		t.Fatal("默认 PostgreSQL 必须通过文件读取密码并统一数据库和日志时区")
	}
	// PG 18 起数据目录位于 /var/lib/postgresql/<major>/docker，挂载点必须是 /var/lib/postgresql。
	if !slices.Contains(postgres.Volumes, "edo-postgres-data:/var/lib/postgresql") || slices.Contains(postgres.Volumes, "edo-postgres-data:/var/lib/postgresql/data") || !strings.Contains(strings.Join(postgres.Healthcheck.Test, " "), "SELECT 1") {
		t.Fatal("PostgreSQL 必须使用持久卷并实际查询目标数据库才能就绪")
	}
	bootstrap := services["bootstrap"]
	if !slices.Contains(bootstrap.Volumes, "edo-postgres-data:/var/lib/postgresql:ro") {
		t.Fatal("初始化必须从同一个 PostgreSQL 卷只读识别数据")
	}
	if !slices.Contains(postgres.Volumes, "./data/bootstrap/postgres:/run/edo-postgres:ro") || slices.Contains(postgres.Volumes, "./data:/app/data") {
		t.Fatal("PostgreSQL 只能挂载独立密码子目录，不能持有 API 加密密钥")
	}
	if web.DependsOn["api"].Condition != "service_healthy" || api.DependsOn["migrate"].Condition != "service_completed_successfully" {
		t.Fatal("Web 启动必须等待 API 健康，API 必须等待迁移成功")
	}
	if !web.ReadOnly || !web.Init || web.User != "101:101" || !slices.Contains(web.SecurityOpt, "no-new-privileges:true") || !slices.Contains(web.CapDrop, "ALL") || !slices.Contains(web.Tmpfs, "/tmp:size=64m,mode=1777") {
		t.Fatal("Web 必须非 root、只读且只在 tmpfs 写入临时文件")
	}
	if len(web.Volumes) != 0 || len(web.Environment) != 0 || !slices.Equal(web.Networks, []string{"edo"}) || !strings.Contains(strings.Join(web.Healthcheck.Test, " "), "http://127.0.0.1:8080/healthz") {
		t.Fatal("Web 不得持有后端密钥、数据卷或构建网络，并且必须提供健康检查")
	}
	if api.Environment["EDO_DOCKER_BUILDER_HOST"] != "tcp://docker-builder:2376" || api.Environment["EDO_DOCKER_BUILDER_TLS_CERT_PATH"] != "/certs/client" || !slices.Contains(api.Volumes, "edo-builder-client-certs:/certs/client:ro") || builder.Environment["DOCKER_TLS_CERTDIR"] != "/certs" {
		t.Fatal("API 到隔离构建器的 mTLS 与只读客户端证书不得降级")
	}
	if !slices.Contains(api.Volumes, "./data:/app/data") || !slices.Contains(migrate.Volumes, "./data:/app/data") || !slices.Equal(builder.Networks, []string{"edo-builder"}) {
		t.Fatal("数据库持久化与构建器网络隔离必须保留")
	}
}

func TestBandwidthExecutorOnlySharesControlSocket(t *testing.T) {
	services := separationComposeServices(t, "docker-compose.yml")
	if services["api"].Privileged || services["api"].Environment["EDO_HOST_ADDRESS"] != "${EDO_HOST_ADDRESS:-}" {
		t.Fatal("API 不应获得特权模式，且必须接收宿主机地址提示")
	}
	executor := services["bandwidth-executor"]
	if len(executor.Profiles) != 0 || executor.Image != services["api"].Image ||
		!slices.Equal(executor.Command, []string{"bandwidth-executor"}) || executor.User != "0:10001" || executor.NetworkMode != "host" ||
		!slices.Equal(executor.CapDrop, []string{"ALL"}) || !slices.Equal(executor.CapAdd, []string{"NET_ADMIN"}) || executor.Privileged ||
		!executor.ReadOnly || !slices.Contains(executor.SecurityOpt, "no-new-privileges:true") || len(executor.Ports) != 0 || len(executor.Environment) != 0 ||
		!slices.Equal(executor.Volumes, []string{"edo-bandwidth:/run/edo-bandwidth"}) {
		t.Fatal("本机带宽服务默认启动，仅允许管理网卡，不能挂载应用配置或接收外部请求")
	}
	for name, s := range services {
		if name == "bandwidth-executor" {
			continue
		}
		if slices.Contains(s.CapAdd, "NET_ADMIN") || s.NetworkMode == "host" {
			t.Fatalf("%s 不能获得宿主网络权限", name)
		}
		for _, v := range s.Volumes {
			if strings.Contains(v, "edo-bandwidth") && (name != "api" || v != "edo-bandwidth:/run/edo-bandwidth:ro") {
				t.Fatalf("%s 不得写入执行器控制目录", name)
			}
		}
	}
	for _, file := range []string{"docker-compose.yml", "docker-compose.control.yml"} {
		if !strings.Contains(separationReadFile(t, file), "edo-bandwidth:/run/edo-bandwidth:ro") {
			t.Fatalf("%s 未接入只读套接字", file)
		}
	}
}

func TestAPIHealthcheckUsesImageCapabilities(t *testing.T) {
	probe := separationComposeServices(t, "docker-compose.yml")["api"].Healthcheck.Test
	if len(probe) != 2 || probe[0] != "CMD-SHELL" || !strings.Contains(separationReadFile(t, "Dockerfile"), "ln -s /app/edo /usr/local/bin/edo") {
		t.Fatal("正式 API 必须提供内置探针和缓存镜像检查入口")
	}
	dev := separationComposeServices(t, "deploy/compose.dev.yml")["api"].Healthcheck.Test
	if !slices.Equal(dev, []string{"CMD", "/out/edo", "healthcheck"}) {
		t.Fatal("开发镜像必须直接调用 Go 就绪检查")
	}
	for _, tc := range []struct {
		name, tools, want string
		fail              bool
	}{
		{"内置探针", "edo", "edo healthcheck", false},
		{"内置探针失败不回退", "edo curl wget", "edo healthcheck", true},
		{"旧版 Debian", "curl", "curl ", false},
		{"旧版 Alpine", "wget", "wget ", false},
		{"缺少检查工具", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name := range strings.FieldsSeq(tc.tools) {
				body := "#!/bin/sh\necho " + name + " \"$@\"\n"
				if name == "edo" && tc.fail {
					body += "exit 1\n"
				}
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(probe[1], "$$", "$")
			script = strings.ReplaceAll(script, "/usr/local/bin/edo", filepath.Join(root, "edo"))
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", script)
			cmd.Env = []string{"PATH=" + root}
			out, err := cmd.Output()
			got := strings.TrimSpace(string(out))
			if (err != nil) != tc.fail || !strings.HasPrefix(got, tc.want) || strings.Contains(got, "\n") {
				t.Fatalf("检查命令错误 %q，退出结果 %v", got, err)
			}
			if (tc.tools == "wget" || tc.tools == "curl") && !strings.HasSuffix(got, "http://127.0.0.1:8080/api/v1/health/ready") {
				t.Fatalf("缓存镜像必须检查同一就绪地址，实际命令 %q", got)
			}
		})
	}
}

func TestSourceBuildComposeReusesProductionServices(t *testing.T) {
	var config struct {
		Include  []struct{ Path []string }
		Services map[string]separationComposeService
	}
	if err := yaml.Unmarshal([]byte(separationReadFile(t, "docker-compose-build.yaml")), &config); err != nil {
		t.Fatalf("解析源码编译配置失败：%v", err)
	}
	if len(config.Include) != 1 || !slices.Equal(config.Include[0].Path, []string{"docker-compose.yml", "deploy/compose.build.yml"}) {
		t.Fatal("源码编译配置必须按顺序引入正式部署和源码构建覆盖文件")
	}
	if len(config.Services) != 0 {
		t.Fatal("源码编译入口不能重复定义服务")
	}
	services := separationComposeServices(t, "deploy/compose.build.yml")
	if len(services) != 4 {
		t.Fatal("源码构建只能覆盖 api、migrate、web 和复用 API 镜像的带宽执行器")
	}
	executor := services["bandwidth-executor"]
	if executor.Image != services["api"].Image || executor.PullPolicy != "never" || executor.Build != nil {
		t.Fatal("带宽执行器必须复用同一份本地 API 镜像，不能单独构建或拉取")
	}
	for _, name := range []string{"api", "migrate", "web"} {
		service := services[name]
		image, file := "${EDO_IMAGE:-edo:local}", "Dockerfile"
		if name == "web" {
			image, file = "${EDO_WEB_IMAGE:-edo-web:local}", "web/Dockerfile"
		}
		build := service.Build
		if build == nil || build.Context != "." || build.Dockerfile != file || build.Target != "" || service.Image != image || service.PullPolicy != "never" {
			t.Fatalf("%s 必须使用 %s 在本地构建独立运行镜像 %s", name, file, image)
		}
		if name == "web" {
			if build.Args["EDO_NPM_REGISTRY"] != "${EDO_NPM_REGISTRY:-https://registry.npmmirror.com}" {
				t.Error("Web 源码构建必须保留 npm 镜像源配置")
			}
		} else if build.Args["EDO_VERSION"] != "${EDO_VERSION:-dev}" || build.Args["GOPROXY"] != "${EDO_GO_PROXY:-https://goproxy.cn,direct}" || build.Args["EDO_ALPINE_MIRROR"] != "${EDO_ALPINE_MIRROR:-https://mirrors.huaweicloud.com}" {
			t.Errorf("%s 源码构建必须保留版本、Go 代理和 Alpine 镜像源配置", name)
		}
	}
}

func TestReleaseWaitsForImagesAndExcludesBuildRecords(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct {
			Needs []string
			Steps []struct {
				Uses string
				With map[string]string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(separationReadFile(t, ".github/workflows/release.yml")), &workflow); err != nil {
		t.Fatalf("解析标签发布配置失败：%v", err)
	}
	release := workflow.Jobs["release"]
	for _, job := range []string{"images", "binaries", "web-dist"} {
		if _, ok := workflow.Jobs[job]; !ok || !slices.Contains(release.Needs, job) {
			t.Fatalf("创建 Release 前必须等待 %s 成功", job)
		}
	}
	images := workflow.Jobs["images"]
	for _, job := range []string{"binaries", "web-dist"} {
		if !slices.Contains(images.Needs, job) {
			t.Fatalf("组装镜像前必须等待 %s 完成", job)
		}
	}
	contexts := map[string]string{
		"Dockerfile":     "api-binaries=${{ runner.temp }}/packages/api",
		"web/Dockerfile": "web-builder=${{ runner.temp }}/packages/web",
	}
	for _, step := range images.Steps {
		if !strings.HasPrefix(step.Uses, "docker/build-push-action@") {
			continue
		}
		file := step.With["file"]
		if want, ok := contexts[file]; !ok || step.With["build-contexts"] != want || step.With["platforms"] != "linux/amd64,linux/arm64" {
			t.Fatalf("%s 必须复用本次发布的产物并构建两个架构", file)
		}
		delete(contexts, file)
	}
	if len(contexts) != 0 {
		t.Fatal("未完整构建 API 和 Web 镜像")
	}
	for _, step := range release.Steps {
		if strings.HasPrefix(step.Uses, "actions/download-artifact@") && step.With["pattern"] == "!*.dockerbuild" {
			return
		}
	}
	t.Fatal("下载发布包时必须排除 Docker 构建记录")
}

func TestProductionComposeUsesNativePlatform(t *testing.T) {
	services := separationComposeServices(t, "docker-compose.yml")
	builds := separationComposeServices(t, "deploy/compose.build.yml")
	for _, group := range []map[string]separationComposeService{services, builds} {
		for name, service := range group {
			if service.Platform != "" || service.Build != nil && len(service.Build.Platforms) != 0 {
				t.Errorf("%s 的运行和构建平台应由 Docker 根据宿主机选择", name)
			}
		}
	}
	base, err := godotenv.Read(".env.example")
	if err != nil {
		t.Fatalf("读取默认环境模板失败：%v", err)
	}
	for _, key := range []string{"COMPOSE_FILE", "DOCKER_DEFAULT_PLATFORM", "EDO_DOCKER_PLATFORM", "EDO_DOCKER_BUILDER_PLATFORM", "EDO_VERSION", "EDO_IMAGE", "EDO_WEB_IMAGE"} {
		if _, exists := base[key]; exists {
			t.Errorf("默认环境模板不应通过 %s 指定平台、部署文件或 EDO 镜像版本", key)
		}
	}
	// 运行依赖经国内镜像源拉取，源码构建的基础镜像独立配置。
	checkImage := func(key, value, repository string) reference.Tagged {
		t.Helper()
		if _, exists := base[key]; exists {
			t.Errorf("默认环境模板应继承 Compose 中的 %s", key)
		}
		image, ok := strings.CutPrefix(value, "${"+key+":-")
		if !ok || !strings.HasSuffix(image, "}") {
			t.Fatalf("缺少 %s 的镜像覆盖或默认值：%s", key, value)
		}
		named, err := reference.ParseNormalizedNamed(strings.TrimSuffix(image, "}"))
		if err != nil {
			t.Fatalf("解析 %s 默认镜像失败：%v", key, err)
		}
		tagged, ok := named.(reference.Tagged)
		if named.Name() != repository || !ok || tagged.Tag() == "latest" {
			t.Fatalf("%s 应使用 %s 和明确版本，实际为 %s", key, repository, named)
		}
		return tagged
	}
	checkRuntime := func(key, service, repository, version string) {
		t.Helper()
		image := checkImage(key, services[service].Image, "docker.m.daocloud.io/library/"+repository)
		pinned, ok := image.(reference.Canonical)
		if image.Tag() != version || !ok || pinned.Digest().Algorithm() != "sha256" {
			t.Errorf("%s 应保留版本 %s 并固定镜像索引摘要，实际为 %s", service, version, image)
		}
	}
	checkRuntime("EDO_BOOTSTRAP_IMAGE", "bootstrap", "alpine", "3.22")
	checkRuntime("EDO_POSTGRES_IMAGE", "postgres", "postgres", "18.6-trixie")
	checkRuntime("EDO_REDIS_IMAGE", "redis", "redis", "7.4.9")
	checkRuntime("EDO_NATS_IMAGE", "nats", "nats", "2.12.12-alpine")
	checkRuntime("EDO_DOCKER_BUILDER_IMAGE", "docker-builder", "docker", "29.8.2-dind")
	const official = "docker.io/library/"
	for _, service := range []string{"api", "migrate", "web"} {
		if builds[service].Build == nil {
			t.Fatalf("源码构建缺少 %s 的构建配置", service)
		}
		args := builds[service].Build.Args
		if service == "web" {
			checkImage("EDO_NODE_BUILD_IMAGE", args["EDO_NODE_BUILD_IMAGE"], official+"node")
			checkImage("EDO_WEB_BASE_IMAGE", args["EDO_WEB_BASE_IMAGE"], official+"nginx")
			continue
		}
		checkImage("EDO_DOCKER_CLI_IMAGE", args["EDO_DOCKER_CLI_IMAGE"], official+"docker")
		checkImage("EDO_GO_BUILD_IMAGE", args["EDO_GO_BUILD_IMAGE"], official+"golang")
		checkImage("EDO_API_BASE_IMAGE", args["EDO_API_BASE_IMAGE"], official+"alpine")
	}
}

func TestDockerAPIRuntimeDoesNotDependOnWebBuild(t *testing.T) {
	dockerfile := separationReadFile(t, "Dockerfile")
	parts := strings.Split(dockerfile, "FROM ${EDO_API_BASE_IMAGE} AS api-runtime\n")
	if len(parts) != 2 {
		t.Fatal("默认最终阶段必须是独立 API 运行时")
	}
	for _, required := range []string{
		"ARG EDO_GO_BUILD_IMAGE=golang:1.26.10-bookworm",
		"FROM --platform=$BUILDPLATFORM ${EDO_GO_BUILD_IMAGE} AS go-source",
		"FROM go-source AS go-builder",
		`CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build`,
		"FROM scratch AS api-binaries",
		"COPY --from=go-builder /out/edo /out/${TARGETARCH}/edo",
		"COPY --from=go-builder /out/terminal-tools /out/terminal-tools",
		"COPY --from=api-binaries --chown=edo:edo /out/${TARGETARCH}/edo /app/edo",
		"COPY --from=api-binaries --chown=edo:edo /out/terminal-tools /app/terminal-tools",
	} {
		if !strings.Contains(dockerfile, required) {
			t.Errorf("缺少 API 构建契约: %s", required)
		}
	}
	for _, forbidden := range []string{"FROM node:", "RUN npm", "--from=web-builder", "-tags=edo_web", "go-release-builder", "EDO_WEB_ROOT"} {
		if strings.Contains(dockerfile, forbidden) {
			t.Errorf("默认 API 构建不得依赖前端产物或内嵌标签: %s", forbidden)
		}
	}
	if strings.Contains(parts[1], "npm") || strings.Contains(parts[1], "node:") {
		t.Fatal("API 运行层不得携带前端工具链")
	}
	_, goSource, ok := strings.Cut(parts[0], "FROM --platform=$BUILDPLATFORM ${EDO_GO_BUILD_IMAGE} AS go-source\n")
	if !ok {
		t.Fatal("缺少 Go 源码构建阶段")
	}
	goSource, _, ok = strings.Cut(goSource, "FROM go-source AS go-builder")
	if !ok {
		t.Fatal("缺少 Go 二进制构建阶段")
	}
	if !strings.Contains(goSource, "COPY cmd/ ./cmd/") || !strings.Contains(goSource, "COPY internal/ ./internal/") {
		t.Fatal("Go 构建层必须显式复制后端编译源码")
	}
	for _, forbidden := range []string{"COPY . .", "COPY web", "COPY deploy", "COPY README"} {
		if strings.Contains(goSource, forbidden) {
			t.Errorf("Go 编译层不得因无关前端或文档变化失效: %s", forbidden)
		}
	}
	dev := separationComposeServices(t, "deploy/compose.dev.yml")
	if dev["api"].Build == nil || dev["web"].Build == nil || dev["api"].Build.Dockerfile != "Dockerfile" || dev["api"].Build.Target != "go-builder" || dev["web"].Build.Dockerfile != "web/Dockerfile" || dev["web"].Build.Target != "web-builder" || !slices.Equal(dev["web"].Ports, []string{"127.0.0.1:${EDO_WEB_PORT:-5173}:5173"}) || !slices.Equal(dev["api"].Ports, []string{"127.0.0.1:${EDO_HTTP_PORT:-8080}:8080"}) {
		t.Fatal("正式分离部署不得改变 Vite 开发模式的构建目标或端口")
	}
}

func TestWebImageUsesIndependentNonRootRuntime(t *testing.T) {
	dockerfile := separationReadFile(t, "web/Dockerfile")
	parts := strings.Split(dockerfile, "FROM ${EDO_WEB_BASE_IMAGE} AS web-runtime\n")
	if len(parts) != 2 {
		t.Fatal("Web 必须使用版本固定的 NGINX 官方稳定镜像")
	}
	for _, required := range []string{"ARG EDO_NODE_BUILD_IMAGE=node:24.16.0-bookworm-slim", "ARG EDO_WEB_BASE_IMAGE=nginx:1.30.6-alpine-slim", "FROM --platform=$BUILDPLATFORM ${EDO_NODE_BUILD_IMAGE} AS web-builder", "RUN npm ci", "RUN npm run build && chmod -R a=rX /src/web/dist", "COPY --chmod=0444 web/nginx.conf /etc/nginx/nginx.conf", "COPY --from=web-builder /src/web/dist/ /usr/share/nginx/html/", "USER 101:101", "ENTRYPOINT [\"nginx\"]", "CMD [\"-g\", \"daemon off;\"]"} {
		if !strings.Contains(dockerfile, required) {
			t.Errorf("缺少 Web 镜像隔离契约: %s", required)
		}
	}
	if strings.Contains(parts[1], "/app/edo") || strings.Contains(parts[1], "npm") || strings.Contains(parts[1], "node:") {
		t.Fatal("Web 运行镜像不得携带后端二进制或 Node 运行时")
	}
	runtime := parts[1]
	configCopy := strings.Index(runtime, "COPY --chmod=0444 web/nginx.conf /etc/nginx/nginx.conf")
	assetsCopy := strings.Index(runtime, "COPY --from=web-builder /src/web/dist/ /usr/share/nginx/html/")
	nonRoot := strings.Index(runtime, "USER 101:101")
	if configCopy < 0 || assetsCopy < 0 || nonRoot < 0 || configCopy >= nonRoot || assetsCopy >= nonRoot {
		t.Fatal("Web 运行层必须先复制公开资源，再切换非 root 用户")
	}
}

func TestWebProxyKeepsStreamingAndCacheBoundaries(t *testing.T) {
	config := separationReadFile(t, "web/nginx.conf")
	for _, required := range []string{
		"pid /tmp/nginx.pid;", "client_body_temp_path /tmp/client_temp;", "proxy_temp_path /tmp/proxy_temp;",
		"resolver 127.0.0.11 valid=10s ipv6=off;", "server api:8080 resolve;",
		"include /etc/nginx/mime.types;", "client_max_body_size 0;", "proxy_http_version 1.1;",
		"proxy_set_header Host $http_host;", "proxy_set_header Upgrade $http_upgrade;", "proxy_set_header Connection $connection_upgrade;",
		"proxy_set_header X-Real-IP $remote_addr;", "proxy_set_header X-Forwarded-For $remote_addr;", "proxy_set_header Forwarded \"\";",
		"proxy_request_buffering off;", "proxy_buffering off;", "proxy_cache off;", "proxy_pass_request_headers on;", "proxy_next_upstream off;",
		"proxy_read_timeout 25h;", "proxy_send_timeout 25h;", "location = /api {", "location ^~ /api/ {", "proxy_pass http://edo_api;",
		"location ^~ /assets/ {", "try_files $uri =404;", "add_header Cache-Control $asset_cache_control always;",
		"default 'no-store';", "200 'public, max-age=31536000, immutable';", "304 'public, max-age=31536000, immutable';",
		"try_files $uri /index.html;", "add_header Cache-Control 'no-store' always;", "add_header X-Content-Type-Options nosniff always;",
	} {
		if !strings.Contains(config, required) {
			t.Errorf("缺少代理、流式输出或缓存契约: %s", required)
		}
	}
	for _, forbidden := range []string{"proxy_pass http://edo_api/;", "proxy_set_header Cookie", "proxy_set_header Authorization", "proxy_set_header Origin", "proxy_set_header Sec-WebSocket-Protocol", "$proxy_add_x_forwarded_for", "$request ", "$request_uri", "$args", "$http_cookie", "$http_authorization"} {
		if strings.Contains(config, forbidden) {
			t.Errorf("代理不得重写认证信息、裁掉 API 前缀或记录敏感查询: %s", forbidden)
		}
	}
}
