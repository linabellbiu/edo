package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	miniredis "github.com/alicebob/miniredis/v2"

	"edo/internal/account"
	"edo/internal/auth"
	"edo/internal/cache"
	"edo/internal/config"
	"edo/internal/testutil"
)

func TestCheckReadiness(t *testing.T) {
	for _, tc := range []struct {
		name      string
		code      int
		body      string
		wantReady bool
	}{
		{"正常", 200, `{"status":"ok"}`, true},
		{"可选构建器离线", 200, `{"status":"degraded"}`, true},
		{"依赖不可用", 503, `{"status":"failed"}`, false},
		{"错误状态", 200, `{"status":"failed"}`, false},
		{"跳转到成功页面", 302, "", false},
		{"无效响应", 200, "unexpected response", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/redirect" {
					_, _ = io.WriteString(w, `{"status":"ok"}`)
					return
				}
				w.Header().Set("Location", "/redirect")
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			if err := checkReadiness(server.URL, time.Second); (err == nil) != tc.wantReady {
				t.Fatalf("期望就绪=%v，实际错误=%v", tc.wantReady, err)
			}
		})
	}
}

func TestCheckReadinessTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	if err := checkReadiness(server.URL, 50*time.Millisecond); err == nil {
		t.Fatal("就绪检查超时必须失败")
	}
}

func TestLoadRuntimeEnvironmentFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("EDO_RUNTIME_ENV_TEST=loaded\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Unsetenv("EDO_RUNTIME_ENV_TEST")
	t.Cleanup(func() { _ = os.Unsetenv("EDO_RUNTIME_ENV_TEST") })
	if err := loadRuntimeEnvironmentFile(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("EDO_RUNTIME_ENV_TEST"); got != "loaded" {
		t.Fatalf("本地二进制未读取 .env: %q", got)
	}
	if err := loadRuntimeEnvironmentFile(filepath.Join(t.TempDir(), ".env")); err != nil {
		t.Fatalf("容器环境缺少 .env 时应继续读取进程环境变量: %v", err)
	}
}

func TestLoadRuntimeEnvironmentFileRejectsInvalidFormatWithoutLeakingValues(t *testing.T) {
	const canary = "EDO_RUNTIME_PUBLIC_SYNTHETIC_CONFIG_VALUE"
	for _, content := range []string{
		"; invalid comment\nEDO_DATABASE_DSN=" + canary + "\n",
		"EDO_DATABASE_DSN=\"" + canary + "\n",
		"INVALID-KEY=" + canary + "\n",
	} {
		t.Run("无效配置", func(t *testing.T) {
			file := filepath.Join(t.TempDir(), ".env")
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				t.Fatal("写入临时配置失败")
			}
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			err := loadRuntimeEnvironmentFile(file)
			if err == nil {
				t.Fatal("无效环境文件应被拒绝")
			}
			if strings.Contains(err.Error(), canary) || strings.Contains(logs.String(), canary) || strings.Contains(err.Error(), "EDO_DATABASE_DSN=") {
				t.Fatal("环境解析错误不得向终端或日志回显配置原文")
			}
			if err.Error() != "环境配置文件格式无效，请检查 .env 中的变量和注释" {
				t.Fatal("环境解析错误应返回稳定中文提示")
			}
			for _, field := range []string{"operation=runtime_environment_load", "file=", "error_kind=invalid_format"} {
				if !strings.Contains(logs.String(), field) {
					t.Fatalf("诊断缺少安全上下文：%s", field)
				}
			}
		})
	}
}

func TestLoadRuntimeEnvironmentFileReportsFileAccessFailure(t *testing.T) {
	file := t.TempDir()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	err := loadRuntimeEnvironmentFile(file)
	if err == nil || err.Error() != "无法读取环境配置文件，请检查 .env 的访问权限" {
		t.Fatal("读取失败应返回稳定的权限提示")
	}
	if !strings.Contains(logs.String(), "error_kind=file_access") || strings.Contains(logs.String(), "error_kind=invalid_format") {
		t.Fatal("文件读取失败不应被当成解析错误")
	}
}

func TestSameDatabaseRecognizesEquivalentSQLiteDSNs(t *testing.T) {
	if !sameDatabase("sqlite", "data/legacy.db", "sqlite", "file:data/legacy.db?_busy_timeout=5000") {
		t.Fatal("等价 SQLite 路径未被识别")
	}
	if sameDatabase("sqlite", "data/source.db", "sqlite", "data/destination.db") {
		t.Fatal("不同 SQLite 路径被错误识别为同一数据库")
	}
}

func TestReadOnlySQLiteDSN(t *testing.T) {
	dsn, err := readOnlySQLiteDSN("data/legacy.db")
	if err != nil || dsn != "file:data/legacy.db?mode=ro" {
		t.Fatalf("生成只读 SQLite DSN 失败: dsn=%q err=%v", dsn, err)
	}
	if _, err := readOnlySQLiteDSN(":memory:"); err == nil {
		t.Fatal("内存 SQLite 不应作为旧数据来源")
	}
	if _, err := readOnlySQLiteDSN("file:data/legacy.db?mode=rw"); err == nil {
		t.Fatal("可写 SQLite DSN 应被拒绝")
	}
}

func TestPasswordResetNotificationsUseConfiguredRedis(t *testing.T) {
	ctx := context.Background()
	server := miniredis.RunT(t)
	cfg := config.Redis{URL: "redis://" + server.Addr() + "/1", KeyPrefix: "edo-reset:", Timeout: time.Second}
	client, err := cache.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	accounts := account.NewService(testutil.NewDatabase(t))
	user, err := accounts.CreateUser(ctx, "reset-cli-notify", "测试", "old-password-123")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := auth.NewInvalidations(client, nil).Subscribe(ctx, user.ID, "synthetic-session")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	closeNotifications := configurePasswordResetInvalidations(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), accounts)
	defer closeNotifications()
	if _, err := accounts.ResetPassword(ctx, user.Username, "reset-password-456"); err != nil {
		t.Fatal(err)
	}
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	message, err := sub.ReceiveMessage(readCtx)
	if err != nil || message.Payload != "stale" {
		t.Fatal("CLI重置未使用相同配置通知在线身份")
	}
}

func TestPasswordResetRemainsAvailableWithoutRedis(t *testing.T) {
	for _, url := range []string{"", "unsupported://synthetic-config"} {
		t.Run(url, func(t *testing.T) {
			ctx := context.Background()
			accounts := account.NewService(testutil.NewDatabase(t))
			user, err := accounts.CreateUser(ctx, "offline-reset", "测试", "old-password-123")
			if err != nil {
				t.Fatal(err)
			}
			closeNotifications := configurePasswordResetInvalidations(ctx, config.Redis{URL: url}, slog.New(slog.NewTextHandler(io.Discard, nil)), accounts)
			defer closeNotifications()
			if _, err := accounts.ResetPassword(ctx, user.Username, "reset-password-456"); err != nil {
				t.Fatal("通知不可用不得阻断离线恢复")
			}
		})
	}
}
