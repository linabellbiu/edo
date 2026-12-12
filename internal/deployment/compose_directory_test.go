package deployment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"unicode/utf8"

	"edo/internal/model"
	"edo/internal/sshdeploy"
)

type composeHomeProbeStub struct {
	home       string
	err        error
	calls      int
	input      sshdeploy.Input
	stderr     string
	result     *sshdeploy.Result
	redactions []string
}

type composeDirectoryRunner struct{ inputs []sshdeploy.Input }

func (r *composeDirectoryRunner) RunHostDeploymentScript(_ context.Context, input sshdeploy.Input) (sshdeploy.Result, error) {
	r.inputs = append(r.inputs, input)
	return sshdeploy.Result{Started: true, ExitCode: 0}, nil
}

func TestComposeDirectorySnapshotPreservesScriptAndScope(t *testing.T) {
	for _, managed := range []bool{true, false} {
		t.Run(fmt.Sprintf("managed=%t", managed), func(t *testing.T) {
			service, db, _ := newDeploymentTestService(t)
			environment, host := createSSHDeploymentResources(t, db)
			target, err := service.CreateTarget(t.Context(), "admin", TargetInput{
				Name: "Compose 部署", Platform: model.DeploymentSSH, EnvironmentID: environment.ID, HostID: host.ID,
				WorkingDirectory: "/home/operator/edo/app/config", RolloutTimeout: 90,
			})
			if err != nil {
				t.Fatal(err)
			}
			runner := &composeDirectoryRunner{}
			service.ssh = runner
			const script = "printf '%s' ok\n"
			input := CommandRequestInput{
				ApplicationID: deploymentTestApplicationID, TargetID: target.ID, PipelineRunID: "compose-directory-run",
				WorkflowNodeID: "deploy", DeploymentPlanID: "compose-plan", PlanKind: model.DeploymentPlanComposeStack,
				ManagedWorkingDirectory: managed, Script: script, TimeoutSeconds: 90,
				ScriptDigest: model.DeploymentPlanExecutionDigest(model.DeploymentPlanComposeStack, script, 90),
			}
			ctx := deploymentPipelineExecutionContext(t, db, target, input.PipelineRunID)
			ctx = WithPreparedFiles(ctx, []sshdeploy.FileInput{{Directory: target.WorkingDirectory, Path: "app.env"}})
			if managed {
				if _, err := service.RequestCommandAndRun(ctx, "operator", input); !errors.Is(err, ErrInvalidTarget) {
					t.Fatalf("手动目标不应允许请求自动创建目录: %v", err)
				}
			}
			input.ComposeDockerSudo = !managed
			if input.ComposeDockerSudo {
				if _, err := service.RequestCommandAndRun(ctx, "operator", input); !errors.Is(err, ErrInvalidTarget) {
					t.Fatal("手动命令不能选择 Compose 主机认证")
				}
				ordinary := input
				ordinary.PlanKind = model.DeploymentPlanScript
				ordinary.ScriptDigest = model.DeploymentPlanExecutionDigest(ordinary.PlanKind, script, 90)
				if _, err := service.RequestCommandSnapshotAndRun(ctx, "operator", *target, ordinary); !errors.Is(err, ErrInvalidTarget) {
					t.Fatal("普通脚本不能使用 Compose 主机认证")
				}
			}
			record, err := service.RequestCommandSnapshotAndRun(ctx, "operator", *target, input)
			if err != nil || record == nil || record.Status != model.DeploymentSucceeded || record.CommandScript != script ||
				record.CommandDigest != input.ScriptDigest || record.WorkingDirectory != target.WorkingDirectory {
				t.Fatalf("执行未保留原始 Compose 脚本和工作目录: %+v %v", record, err)
			}
			if len(runner.inputs) != 2 || runner.inputs[0].Script != ":" || runner.inputs[1].Script != script {
				t.Fatal("文件传输和正式部署均应使用原始脚本")
			}
			if runner.inputs[0].ComposeDockerSudo || runner.inputs[1].ComposeDockerSudo != input.ComposeDockerSudo {
				t.Fatal("只有启用 sudo 的正式 Compose 命令可以使用主机认证")
			}
			for _, call := range runner.inputs {
				if call.ManagedWorkingDirectory != managed || call.WorkingDirectory != target.WorkingDirectory ||
					call.HostID != host.ID || call.EnvironmentID != environment.ID {
					t.Fatal("执行未沿用快照中的目录管理标记、主机和环境")
				}
			}
		})
	}
}

func (r *composeHomeProbeStub) RunHostDeploymentScript(_ context.Context, input sshdeploy.Input) (sshdeploy.Result, error) {
	r.calls++
	r.input = input
	if input.OnDiagnosticRedactions != nil {
		input.OnDiagnosticRedactions(r.redactions...)
	}
	_, _ = io.WriteString(input.Stdout, r.home)
	_, _ = io.WriteString(input.Stderr, r.stderr)
	if r.result != nil {
		return *r.result, r.err
	}
	return sshdeploy.Result{Started: true, ExitCode: 0}, r.err
}

func TestComposeDirectoryKeepsActualProbeDiagnosticsWithoutHomeOrCredentials(t *testing.T) {
	for _, tc := range []struct {
		name         string
		result       sshdeploy.Result
		home, stderr string
		cause        error
		want         error
	}{
		{"not-started", sshdeploy.Result{ExitCode: -1}, "", "", fmt.Errorf("%w: dial tcp 192.0.2.10:22: connection refused password-actual", sshdeploy.ErrHostUnavailable), ErrComposeDirectoryHostUnavailable},
		{"missing-home", sshdeploy.Result{Started: true, ExitCode: 2}, "", "sh: 1: HOME: parameter not set\npassword-actual\n", sshdeploy.ErrCommandFailed, ErrComposeDirectoryUnavailable},
		{"timeout", sshdeploy.Result{Started: true, ExitCode: -1}, "/home/private-user", "partial terminal output\n/home/private-user\n", context.DeadlineExceeded, ErrComposeDirectoryTimeout},
		{"invalid-home", sshdeploy.Result{Started: true, ExitCode: 0}, "configuration:\n  private: body", "", nil, ErrComposeHomeInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &composeHomeProbeStub{home: tc.home, stderr: tc.stderr, result: &tc.result, err: tc.cause, redactions: []string{"password-actual"}}
			var logs bytes.Buffer
			s := NewService(nil, nil, nil, runner, nil, "", slog.New(slog.NewTextHandler(&logs, nil)))
			_, err := s.ResolveComposeWorkingDirectory(context.Background(), model.DeploymentTarget{Platform: model.DeploymentSSH, HostID: "host"}, "app")
			var diagnostic interface{ Diagnostic() string }
			if !errors.Is(err, tc.want) || !errors.As(err, &diagnostic) {
				t.Fatalf("探测失败分类或诊断丢失: %v", err)
			}
			detail := diagnostic.Diagnostic()
			if !strings.Contains(detail, fmt.Sprintf("Started=%t ExitCode=%d", tc.result.Started, tc.result.ExitCode)) {
				t.Fatalf("实际执行状态丢失: %s", detail)
			}
			for _, secret := range []string{"password-actual", "/home/private-user", "configuration:", "private: body"} {
				if strings.Contains(detail, secret) || strings.Contains(logs.String(), secret) || strings.Contains(err.Error(), secret) {
					t.Fatalf("诊断或服务日志泄漏敏感数据: %q", secret)
				}
			}
			if tc.stderr == "" && strings.Contains(detail, "stderr:") {
				t.Fatal("没有真实stderr时不得补造输出")
			}
			if tc.name == "missing-home" && !strings.Contains(detail, "sh: 1: HOME: parameter not set") {
				t.Fatal("缺失HOME的真实shell错误未保留")
			}
			if tc.name == "not-started" && !strings.Contains(detail, "connection refused") {
				t.Fatal("实际连接错误未保留")
			}
			if strings.Contains(detail, "stdout:") {
				t.Fatal("HOME标准输出不得展示")
			}
		})
	}
}

func TestComposeDirectoryDiagnosticBoundsAndTruncatedSecrets(t *testing.T) {
	secret := strings.Repeat("private-secret", 700)
	runner := &composeHomeProbeStub{stderr: "sh: HOME not set\n" + secret, result: &sshdeploy.Result{Started: true, ExitCode: 2}, redactions: []string{secret}}
	s := NewService(nil, nil, nil, runner, nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, err := s.ResolveComposeWorkingDirectory(context.Background(), model.DeploymentTarget{Platform: model.DeploymentSSH, HostID: "host"}, "app")
	var diagnostic interface{ Diagnostic() string }
	if !errors.As(err, &diagnostic) {
		t.Fatalf("缺少实际探测诊断: %v", err)
	}
	detail := diagnostic.Diagnostic()
	if len(detail) > 8*1024 || !utf8.ValidString(detail) || strings.Contains(detail, "private-secret") || !strings.Contains(detail, "sh: HOME not set") || !strings.Contains(detail, "截断") {
		t.Fatalf("截断或脱敏失败: %q", detail)
	}
}

func TestComposeDirectoryUsesTargetHomeWithoutWritingFiles(t *testing.T) {
	runner := &composeHomeProbeStub{home: "/home/deploy user"}
	s := NewService(nil, nil, nil, runner, nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	target := model.DeploymentTarget{ID: "target", Platform: model.DeploymentSSH, HostID: "host", EnvironmentID: "env"}
	directory, err := s.ResolveComposeWorkingDirectory(context.Background(), target, "orders_app")
	if err != nil || directory != "/home/deploy user/edo/orders_app/config" {
		t.Fatalf("自动目录错误：%q %v", directory, err)
	}
	if runner.calls != 1 || runner.input.HostID != "host" || runner.input.EnvironmentID != "env" || runner.input.Script != `printf '%s' "${HOME:?}"` || len(runner.input.Files) != 0 || len(runner.input.Environment) != 0 {
		t.Fatal("目录检测应只在准确主机读取 HOME，不得创建目录或注入用户文本")
	}
	target.WorkingDirectory = "/srv/existing"
	directory, err = s.ResolveComposeWorkingDirectory(context.Background(), target, "orders_app")
	if err != nil || directory != target.WorkingDirectory || runner.calls != 1 {
		t.Fatal("已有目录不应改变或额外探测")
	}
}

func TestComposeDirectoryRejectsInvalidOrFailedProbe(t *testing.T) {
	for _, home := range []string{"", "relative", "/home/user\n", "/home/../user", "/" + strings.Repeat("a", 1025)} {
		runner := &composeHomeProbeStub{home: home}
		s := NewService(nil, nil, nil, runner, nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
		_, err := s.ResolveComposeWorkingDirectory(context.Background(), model.DeploymentTarget{Platform: model.DeploymentSSH, HostID: "host", EnvironmentID: "env"}, "orders_app")
		if !errors.Is(err, ErrComposeDirectoryUnavailable) {
			t.Fatalf("无效目录未拒绝：%q %v", home, err)
		}
	}
	runner := &composeHomeProbeStub{home: "/home/user", err: errors.New("private connection details")}
	s := NewService(nil, nil, nil, runner, nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, err := s.ResolveComposeWorkingDirectory(context.Background(), model.DeploymentTarget{Platform: model.DeploymentSSH, HostID: "host", EnvironmentID: "env"}, "orders_app")
	if err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("原始连接信息不能对外返回")
	}
}

func TestManagedComposeDirectoryRestoreRequiresOriginalSnapshotMarker(t *testing.T) {
	source := &model.DeploymentRecord{TargetID: "target", WorkflowNodeID: "deploy", DeploymentPlanKind: model.DeploymentPlanComposeStack, WorkingDirectory: "/home/user/edo/app/config"}
	for _, managed := range []bool{false, true} {
		data, _ := json.Marshal(map[string]any{"deployment_targets": map[string]any{"deploy": map[string]any{"id": "target", "working_directory": source.WorkingDirectory, "managed_working_directory": managed}}})
		target := &model.DeploymentTarget{ID: "target"}
		restoreManagedComposeDirectory(source, model.PipelineRun{WorkflowSnapshot: string(data)}, target)
		if (target.WorkingDirectory == source.WorkingDirectory) != managed {
			t.Fatal("仅可恢复原运行固定的自动目录")
		}
		target = &model.DeploymentTarget{ID: "target", WorkingDirectory: "/srv/changed"}
		restoreManagedComposeDirectory(source, model.PipelineRun{WorkflowSnapshot: string(data)}, target)
		if target.WorkingDirectory != "/srv/changed" {
			t.Fatal("不能覆盖修改后的显式目录")
		}
	}
}

func TestComposeDirectoryFailureKeepsSafeCause(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		want  error
	}{
		{"deadline", context.DeadlineExceeded, ErrComposeDirectoryTimeout},
		{"canceled", context.Canceled, ErrComposeDirectoryCanceled},
		{"host", fmt.Errorf("%w: private host password", sshdeploy.ErrHostUnavailable), ErrComposeDirectoryHostUnavailable},
		{"network-timeout", &net.DNSError{Err: "private dns password", Name: "private.example", IsTimeout: true}, ErrComposeDirectoryTimeout},
		{"unknown-not-guessed", errors.New("connection refused timeout forbidden password"), ErrComposeDirectoryUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &composeHomeProbeStub{home: "/home/user", err: tc.cause}
			s := NewService(nil, nil, nil, runner, nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
			_, err := s.ResolveComposeWorkingDirectory(context.Background(), model.DeploymentTarget{Platform: model.DeploymentSSH, HostID: "host", EnvironmentID: "env"}, "app")
			if !errors.Is(err, tc.want) || !errors.Is(err, ErrComposeDirectoryUnavailable) {
				t.Fatalf("未保留稳定错误分类: %v", err)
			}
			if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "password") {
				t.Fatal("内部错误泄漏")
			}
		})
	}
}
