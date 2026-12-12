package sshdeploy

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edo/internal/testutil"

	"edo/internal/config"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/secret"
)

func TestDeploymentScriptInputKeepsExactScriptAndQuotesFixedMetadata(t *testing.T) {
	script := "printf '%s' \"$EDO_PIPELINE_RUN_ID\"  \n# 保留末尾空白\t"
	body, err := deploymentScriptInput(Input{
		WorkingDirectory: "/srv/team's app",
		Script:           script,
		Environment: map[string]string{
			"EDO_PIPELINE_RUN_ID": "run'$(touch /tmp/not-allowed)",
			"EDO_APPLICATION_ID":  "application-1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(body, script) {
		t.Fatalf("部署脚本原始字节未保持在输入末尾: %q", body)
	}
	if !strings.Contains(body, "export EDO_PIPELINE_RUN_ID='run'\"'\"'$(touch /tmp/not-allowed)'\n") ||
		!strings.Contains(body, "cd '/srv/team'\"'\"'s app'\n") {
		t.Fatalf("SSH 元数据或目录没有安全引用: %q", body)
	}
	if strings.Index(body, "EDO_APPLICATION_ID") > strings.Index(body, "EDO_PIPELINE_RUN_ID") {
		t.Fatalf("固定环境变量应按键排序，保证输入稳定: %q", body)
	}
}

func TestDeploymentScriptInputRejectsUnexpectedEnvironmentAndWorkingDirectory(t *testing.T) {
	if _, err := deploymentScriptInput(Input{
		Script: "echo ok", Environment: map[string]string{"PATH": "/tmp"},
	}); !errors.Is(err, ErrInvalidScript) {
		t.Fatalf("只允许注入固定 EDO 元数据: %v", err)
	}
	for _, value := range []string{"relative", "/srv/../etc", "/srv//app", "/srv/app\nnext"} {
		if normalized := normalizeWorkingDirectory(value); normalized != "" {
			t.Fatalf("无效工作目录未被拒绝: value=%q normalized=%q", value, normalized)
		}
	}
	if normalized := normalizeWorkingDirectory("/srv/edo"); normalized != "/srv/edo" {
		t.Fatalf("有效工作目录被错误修改: %q", normalized)
	}
}

func TestCommandErrorExposesStableCategoryAndExitCode(t *testing.T) {
	err := &CommandError{ExitCode: 23, cause: errors.New("remote detail")}
	if !errors.Is(err, ErrCommandFailed) || err.ExitCode != 23 || !strings.Contains(err.Error(), "退出码 23") {
		t.Fatalf("命令失败错误没有保留稳定分类和退出码: %v", err)
	}
}

func TestManagedWorkingDirectoryFirstAndRepeatedDeployment(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "edo", "team's app", "config")
	t.Setenv("HOME", t.TempDir())
	var output bytes.Buffer
	input := Input{
		WorkingDirectory: directory, ManagedWorkingDirectory: true, Timeout: 30 * time.Second,
		Script: "pwd -P\nprintf x >> runs\n", Stdout: &output,
	}
	for run := 1; run <= 2; run++ {
		output.Reset()
		result, err := runLocalDeploymentScript(t.Context(), input, "")
		if err != nil || result.ExitCode != 0 || strings.TrimSpace(output.String()) != directory {
			t.Fatalf("第 %d 次未进入冻结目录: result=%+v err=%v output=%q", run, result, err, output.String())
		}
		body, err := os.ReadFile(filepath.Join(directory, "runs"))
		if err != nil || string(body) != strings.Repeat("x", run) {
			t.Fatalf("第 %d 次执行未保留已有文件: %q %v", run, body, err)
		}
	}
}

func TestManagedWorkingDirectoryRejectsSymlinksAndLeavesManualPathsAlone(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	destination := t.TempDir()
	if err := os.Symlink(destination, link); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{link, filepath.Join(link, "app", "config")} {
		var output bytes.Buffer
		input := Input{WorkingDirectory: directory, ManagedWorkingDirectory: true, Timeout: 30 * time.Second, Script: "echo ran", Stdout: &output}
		if _, err := runLocalDeploymentScript(t.Context(), input, ""); !errors.Is(err, ErrCommandFailed) || output.Len() != 0 {
			t.Fatalf("未拒绝含符号链接的目录: %q %v", directory, err)
		}
	}
	if entries, err := os.ReadDir(destination); err != nil || len(entries) != 0 {
		t.Fatalf("符号链接指向的目录不应变动: %v %v", entries, err)
	}
	for _, directory := range []string{"", "~/edo/app/config", "relative", "/srv/../app"} {
		if _, err := deploymentScriptInput(Input{WorkingDirectory: directory, ManagedWorkingDirectory: true, Script: ":"}); !errors.Is(err, ErrInvalidScript) {
			t.Fatalf("未拒绝非绝对或未规范化的自动目录: %q %v", directory, err)
		}
	}
	manual := Input{WorkingDirectory: filepath.Join(root, "edo", "app", "config"), Timeout: 30 * time.Second, Script: ":"}
	if _, err := runLocalDeploymentScript(t.Context(), manual, ""); !errors.Is(err, ErrCommandFailed) {
		t.Fatalf("手动指定且不存在的目录应执行失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "edo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("手动指定的目录不应自动创建: %v", err)
	}
}

func TestRunHostDeploymentScriptExecutesLocalSnapshot(t *testing.T) {
	db, err := testutil.OpenDatabase(t)
	if err != nil {
		t.Fatalf("打开本地命令测试数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = database.Close(db) })
	if err := database.Migrate(context.Background(), db); err != nil {
		t.Fatalf("迁移本地命令测试数据库失败: %v", err)
	}
	now := time.Now().UTC()
	environment := model.Environment{
		ID: "environment-local-exec", Name: "本地命令测试", Level: model.EnvironmentDevelopment,
		IsActive: true, CreatedBy: "admin", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&environment).Error; err != nil {
		t.Fatalf("创建本地命令测试环境失败: %v", err)
	}
	if err := db.Model(&model.Host{}).Where("uuid = ?", model.BuiltinLocalHostID).
		Update("is_active", true).Error; err != nil {
		t.Fatalf("绑定本地主机测试环境失败: %v", err)
	}
	if err := db.Create(&model.EnvironmentHost{
		EnvironmentID: environment.ID, HostID: model.BuiltinLocalHostID, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("绑定本地主机测试环境失败: %v", err)
	}
	capability := model.HostCapability{
		HostID: model.BuiltinLocalHostID, Kind: model.HostCapabilityLocalExec,
		Status: model.HostCapabilityReady, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Where("host_id = ? AND kind = ?", capability.HostID, capability.Kind).
		Assign(map[string]any{"status": model.HostCapabilityReady, "updated_at": now}).
		FirstOrCreate(&capability).Error; err != nil {
		t.Fatalf("创建本地执行能力失败: %v", err)
	}
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	secretManager, err := secret.New(key)
	if err != nil {
		t.Fatalf("初始化测试密钥失败: %v", err)
	}
	service := NewService(db, secretManager, config.Runtime{})
	if err := db.Model(&model.Environment{}).Where("uuid = ?", environment.ID).
		Updates(map[string]any{"level": model.EnvironmentProduction, "is_active": false, "project_id": "other-project"}).Error; err != nil {
		t.Fatalf("修改旧环境安全级别兼容列失败: %v", err)
	}
	if err := db.Where("environment_id = ? AND host_id = ?", environment.ID, model.BuiltinLocalHostID).Delete(&model.EnvironmentHost{}).Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDO_SECRETS_KEY", "must-not-be-inherited")
	var stdout, stderr bytes.Buffer
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: "admin", ProjectID: "another-project", DepartmentID: database.DefaultDepartmentID})
	result, err := service.RunHostDeploymentScript(ctx, Input{
		HostID: model.BuiltinLocalHostID, EnvironmentID: environment.ID,
		WorkingDirectory: t.TempDir(),
		Script: "if [ -n \"${EDO_SECRETS_KEY+x}\" ]; then exit 99; fi\n" +
			"printf '%s' \"$EDO_PIPELINE_RUN_ID\"; printf 'stderr-output' >&2; exit 7\n",
		Timeout: 30 * time.Second, Environment: map[string]string{"EDO_PIPELINE_RUN_ID": "run-local"},
		Stdout: &stdout, Stderr: &stderr,
	})
	if !errors.Is(err, ErrCommandFailed) || !result.Started || result.ExitCode != 7 {
		t.Fatalf("本地脚本退出状态未被正确保留: result=%+v err=%v", result, err)
	}
	if stdout.String() != "run-local" || stderr.String() != "stderr-output" {
		t.Fatalf("本地脚本输出未完整归档: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestLocalCommandEnvironmentUsesBuilderWithoutLeakingEDOConfiguration(t *testing.T) {
	t.Setenv("EDO_SECRETS_KEY", "secret")
	t.Setenv("DOCKER_HOST", "tcp://ignored:2375")
	environment := localCommandEnvironment("tcp://docker-builder:2375")
	joined := strings.Join(environment, "\n")
	if strings.Contains(joined, "EDO_SECRETS_KEY") || strings.Contains(joined, "secret") {
		t.Fatalf("本地脚本不得继承 EDO 进程密钥: %q", joined)
	}
	if !strings.Contains(joined, "DOCKER_HOST=tcp://docker-builder:2375") || strings.Contains(joined, "ignored") {
		t.Fatalf("容器模式应显式使用隔离的 Docker 构建运行时: %q", joined)
	}
}

func TestLocalShellPathRejectsMissingShell(t *testing.T) {
	if _, err := localShellPath(func(string) (string, error) {
		return "", errors.New("not found")
	}); !errors.Is(err, ErrLocalExecUnsupported) {
		t.Fatalf("缺少 sh 时不应声称支持本地执行: %v", err)
	}
}
