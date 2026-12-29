package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadComposeRuntimeUsesCodeDefaultsAndExplicitOverrides(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("EDO_CONTAINER_DATA_DIRECTORY", directory)
	for _, key := range []string{"EDO_BUILD_DIRECTORY", "EDO_ARTIFACTS_DIRECTORY", "EDO_GIT_DIRECTORY", "EDO_GIT_CACHE_DIRECTORY", "EDO_LOG_FILE_ENABLED", "EDO_ARTIFACTS_MAX_BYTES"} {
		t.Setenv(key, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Logging.Directory != filepath.Join(directory, "logs") || !cfg.Logging.FileEnabled ||
		cfg.Artifacts.BuildDirectory != filepath.Join(directory, "builds") || cfg.Artifacts.Directory != filepath.Join(directory, "artifacts") ||
		cfg.Git.Directory != filepath.Join(directory, "repositories") || cfg.Git.CacheDirectory != filepath.Join(directory, "cache") ||
		cfg.Artifacts.MaxBytes != defaultArtifactsMaxBytes {
		t.Fatalf("容器默认目录或上限错误：%+v %+v %+v", cfg.Logging, cfg.Artifacts, cfg.Git)
	}
	customBuild := filepath.Join(directory, "custom-builds")
	t.Setenv("EDO_BUILD_DIRECTORY", customBuild)
	t.Setenv("EDO_LOG_FILE_ENABLED", "false")
	t.Setenv("EDO_ARTIFACTS_MAX_BYTES", "1048576")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Artifacts.BuildDirectory != customBuild || cfg.Logging.FileEnabled || cfg.Artifacts.MaxBytes != 1048576 {
		t.Fatal("显式容器覆盖未生效")
	}
}

func TestLoadRejectsExplicitEmptyDatabaseConfig(t *testing.T) {
	t.Setenv("EDO_DATABASE_DRIVER", "postgres")
	t.Setenv("EDO_DATABASE_DSN", "")
	if _, err := Load(); err == nil {
		t.Fatal("显式空数据库配置应返回错误")
	}
}

func TestLoadParsesTypedEnvironmentValues(t *testing.T) {
	t.Setenv("EDO_ENV", "production")
	t.Setenv("EDO_AUTH_COOKIE_SECURE", "")
	t.Setenv("EDO_SERVER_READ_TIMEOUT", "23s")
	t.Setenv("EDO_NATS_MAX_ATTEMPTS", "6")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("解析类型化环境变量失败: %v", err)
	}
	if !cfg.Auth.CookieSecure || cfg.Server.ReadTimeout != 23*time.Second || cfg.NATS.MaxAttempts != 6 {
		t.Fatalf("类型化环境变量结果错误: secure=%v timeout=%s attempts=%d",
			cfg.Auth.CookieSecure, cfg.Server.ReadTimeout, cfg.NATS.MaxAttempts)
	}
}

func TestLoadParsesBuilderMaintenanceSettings(t *testing.T) {
	t.Setenv("EDO_DOCKER_BUILDER_HOST", "tcp://builder.example.com:2376")
	t.Setenv("EDO_DOCKER_BUILDER_TLS_CERT_PATH", "/certs/client")
	for _, key := range []string{"EDO_DOCKER_BUILDER_GC_INTERVAL", "EDO_DOCKER_BUILDER_GC_KEEP", "EDO_DOCKER_BUILDER_GC_MAX_BYTES"} {
		t.Setenv(key, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("加载构建器回收默认值失败: %v", err)
	}
	if cfg.Runtime.BuilderGCInterval != 24*time.Hour || cfg.Runtime.BuilderGCKeep != 168*time.Hour || cfg.Runtime.BuilderGCMaxBytes != 5<<30 {
		t.Fatalf("构建器回收默认值错误：%s %s %d",
			cfg.Runtime.BuilderGCInterval, cfg.Runtime.BuilderGCKeep, cfg.Runtime.BuilderGCMaxBytes)
	}
	t.Setenv("EDO_DOCKER_BUILDER_GC_INTERVAL", "0s")
	t.Setenv("EDO_DOCKER_BUILDER_GC_KEEP", "48h")
	t.Setenv("EDO_DOCKER_BUILDER_GC_MAX_BYTES", "1073741824")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("加载构建器回收覆盖值失败: %v", err)
	}
	if cfg.Runtime.BuilderGCInterval != 0 || cfg.Runtime.BuilderGCKeep != 48*time.Hour || cfg.Runtime.BuilderGCMaxBytes != 1<<30 {
		t.Fatal("构建器回收覆盖值未生效")
	}
}

func TestLoadRejectsInvalidBoolean(t *testing.T) {
	t.Setenv("EDO_AUTH_COOKIE_SECURE", "invalid")
	if _, err := Load(); err == nil {
		t.Fatal("非法布尔环境变量必须返回错误")
	}
}

func TestValidateOnlyPostgres(t *testing.T) {
	cfg := validConfig()
	cfg.Database.Driver = "postgres"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("PostgreSQL 应被支持: %v", err)
	}
	cfg.Database.Driver = "mysql"
	if err := cfg.Validate(); err == nil || err.Error() != "数据库仅支持 PostgreSQL" {
		t.Fatalf("不支持的数据库必须在启动前拒绝: %v", err)
	}
}

func TestLoadDoesNotSwitchLegacyFileToDefaultPostgres(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EDO_CONTAINER_DATA_DIRECTORY", dir)
	for _, k := range []string{"EDO_DATABASE_DRIVER", "EDO_DATABASE_DSN"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Load()
	if err != nil || cfg.Database.Driver != "postgres" {
		t.Fatalf("全新配置应默认使用 PostgreSQL: %v", err)
	}
	path := filepath.Join(dir, "edo.db")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("不应自动切换旧数据库")
	}
	t.Setenv("EDO_DATABASE_DSN", "host=localhost dbname=edo")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatal("不应修改原数据文件")
	}
}

func TestLoadRejectsRetiredDatabaseDriver(t *testing.T) {
	t.Setenv("EDO_DATABASE_DRIVER", "file")
	t.Setenv("EDO_DATABASE_DSN", "data/edo.db")
	if _, err := Load(); err == nil {
		t.Fatal("不应打开旧文件或自动切换数据库")
	}
}

func TestValidateRejectsUnlimitedAttempts(t *testing.T) {
	cfg := validConfig()
	cfg.NATS.MaxAttempts = -1
	if err := cfg.Validate(); err == nil {
		t.Fatal("无限重试配置必须被拒绝")
	}
}

func TestValidateRejectsInvalidStreamCapacity(t *testing.T) {
	cfg := validConfig()
	cfg.NATS.MaxBytes = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("无效的 NATS Stream 容量必须被拒绝")
	}
}

func TestValidateRejectsNegativeBuilderMaintenance(t *testing.T) {
	cfg := validConfig()
	cfg.Runtime.BuilderGCInterval = -time.Hour
	if err := cfg.Validate(); err == nil {
		t.Fatal("负数的构建器回收间隔必须被拒绝")
	}
}

func TestValidateRejectsInvalidDockerBuilderHost(t *testing.T) {
	cfg := validConfig()
	cfg.Runtime.DockerBuilderHost = "ssh://builder.example.com"
	if err := cfg.Validate(); err == nil {
		t.Fatal("非 Docker API 地址不应作为 Docker 构建运行时")
	}
}

func TestDockerBuilderRejectsHostAlias(t *testing.T) {
	const alias = "tcp://HOST.docker.internal.:2376"
	t.Setenv("DOCKER_HOST", alias)
	if validDockerBuilderRuntime(alias, "/certs/client") || validDockerBuilderRuntime("", "") {
		t.Fatal("显式配置和默认 Docker 环境都不能使用宿主机别名")
	}
	if !validDockerBuilderRuntime("tcp://docker-builder:2376", "/certs/client") {
		t.Fatal("显式指定的 DinD 服务不应受默认环境影响")
	}
}

func TestValidateRequiresMTLSForExplicitDockerBuilderTCP(t *testing.T) {
	for _, test := range []struct {
		name     string
		host     string
		certPath string
	}{
		{name: "TCP 缺少证书", host: "tcp://docker-builder:2376"},
		{name: "TCP 相对证书目录", host: "tcp://docker-builder:2376", certPath: "certs/client"},
		{name: "Unix 不应配置证书", host: "unix:///var/run/docker.sock", certPath: "/certs/client"},
		{name: "本机自动连接不应配置专用证书", certPath: "/certs/client"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Runtime.DockerBuilderHost = test.host
			cfg.Runtime.DockerBuilderTLSCertPath = test.certPath
			if err := cfg.Validate(); err == nil {
				t.Fatal("不安全或不一致的 Docker 构建运行时配置必须被拒绝")
			}
		})
	}
	cfg := validConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("显式 TCP mTLS 构建运行时应通过校验: %v", err)
	}
}

func TestLoadUsesLocalDockerByDefault(t *testing.T) {
	t.Setenv("EDO_DOCKER_BUILDER_HOST", "")
	t.Setenv("EDO_DOCKER_BUILDER_TLS_CERT_PATH", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("加载本地 Docker 默认配置失败: %v", err)
	}
	if cfg.Runtime.DockerBuilderHost != "" || cfg.Runtime.DockerBuilderTLSCertPath != "" {
		t.Fatalf("二进制默认不应指向 DinD: host=%q cert_path=%q",
			cfg.Runtime.DockerBuilderHost, cfg.Runtime.DockerBuilderTLSCertPath)
	}
}

func TestLoadUsesArtifactDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("加载制品默认配置失败: %v", err)
	}
	if cfg.Artifacts.BuildDirectory != "data/builds" || cfg.Artifacts.Directory != "data/artifacts" || cfg.Artifacts.MaxBytes != 1024*1024*1024 {
		t.Fatalf("构建与制品默认配置错误: build_directory=%q directory=%q max_bytes=%d", cfg.Artifacts.BuildDirectory, cfg.Artifacts.Directory, cfg.Artifacts.MaxBytes)
	}
	if cfg.Git.Directory != "data/repositories" || cfg.Git.CacheDirectory != "data/cache" {
		t.Fatalf("仓库目录默认配置错误: build=%q cache=%q", cfg.Git.Directory, cfg.Git.CacheDirectory)
	}
}

func TestLoadUsesGitCacheDefault(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Git.Directory != "data/repositories" {
		t.Fatalf("Git 仓库缓存默认目录错误: %q", cfg.Git.Directory)
	}
}

func TestLoadUsesAndValidatesFileLoggingDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("加载运行日志默认配置失败: %v", err)
	}
	if !cfg.Logging.FileEnabled || cfg.Logging.Directory != "logs" ||
		cfg.Logging.MaxFileSizeMB != 100 || cfg.Logging.CompressAfterDays != 3 {
		t.Fatalf("运行日志默认配置错误: %+v", cfg.Logging)
	}

	t.Setenv("EDO_LOG_MAX_FILE_SIZE_MB", "0")
	if _, err := Load(); err == nil {
		t.Fatal("无效的日志文件大小上限必须被拒绝")
	}
}

func TestValidateRejectsInvalidArtifactLimit(t *testing.T) {
	cfg := validConfig()
	cfg.Artifacts.MaxBytes = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("无效的制品大小限制必须被拒绝")
	}
}

func validConfig() Config {
	return Config{
		Server: Server{
			ReadTimeout: time.Second, WriteTimeout: time.Second,
			IdleTimeout: time.Second, ShutdownTimeout: time.Second,
		},
		Auth: Auth{
			SessionTTL: time.Hour, CookieName: "edo_session",
			LoginMaxFailure: 5, LoginWindow: time.Minute,
		},
		Database: Database{Driver: "postgres", DSN: "host=localhost dbname=edo", MaxOpenConns: 1, MaxIdleConns: 1},
		Redis:    Redis{KeyPrefix: "edo:", Timeout: time.Second},
		NATS: NATS{
			Stream:        "edo_tasks",
			DeadStream:    "edo_dead",
			SubjectPrefix: "edo.task",
			DeadSubject:   "edo.dead.task.v1",
			MaxAttempts:   DefaultMaxAttempts,
			Replicas:      1,
			Timeout:       time.Second,
			MaxAge:        time.Hour,
			MaxBytes:      512 * 1024 * 1024,
			DeadMaxBytes:  256 * 1024 * 1024,
		},
		Worker: Worker{
			Concurrency: 1, TaskTimeout: time.Minute,
			LeaseDuration: 30 * time.Second, ShutdownTimeout: time.Second,
		},
		Git: Git{Timeout: time.Second, Directory: "data/repositories", CacheDirectory: "data/cache"},
		Runtime: Runtime{
			ConnectTimeout: time.Second, RequestTimeout: time.Second,
			TerminalMaxDuration: time.Hour, DockerBuilderHost: "tcp://docker-builder:2376",
			DockerBuilderTLSCertPath: "/certs/client",
		},
		Scheduler: Scheduler{PollInterval: 15 * time.Second},
		Artifacts: Artifacts{BuildDirectory: "data/builds", Directory: "data/artifacts", MaxBytes: 1024 * 1024 * 1024},
	}
}
