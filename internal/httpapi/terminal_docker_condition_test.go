package httpapi

import (
	"errors"
	"strings"
	"testing"

	"edo/internal/dockerengine"
	terminalservice "edo/internal/terminal"
)

func TestTerminalDockerConditionMessageNeverExposesInternalError(t *testing.T) {
	private := errors.New("private infrastructure fixture")
	for _, reason := range []error{
		dockerengine.ErrTerminalInit, dockerengine.ErrTerminalPID, dockerengine.ErrTerminalPaused,
		dockerengine.ErrTerminalRestarting, dockerengine.ErrTerminalStopped,
		terminalservice.ErrDockerImagePlatform, terminalservice.ErrDockerHostPlatform, terminalservice.ErrDockerImageInspect,
		terminalservice.ErrDockerInspect, terminalservice.ErrDockerExecCreate, terminalservice.ErrDockerHandshake,
	} {
		if got := terminalOpenErrorMessage(errors.Join(reason, terminalservice.ErrDockerTerminalConditions, private)); got != reason.Error() {
			t.Errorf("没有优先展示安全的具体诊断 %q: %q", reason, got)
		}
	}
	for _, diagnostic := range []error{terminalservice.ErrDockerHelperConnection, terminalservice.ErrDockerHelperTimeout, terminalservice.ErrDockerHelperWriteDenied, terminalservice.ErrDockerHelperReadOnly, terminalservice.ErrDockerHelperUnavailable} {
		if got := terminalOpenErrorMessage(errors.Join(diagnostic, private)); got != diagnostic.Error() {
			t.Fatal("终端准备错误未安全区分诊断类别", got)
		}
	}
	if got := terminalOpenErrorMessage(errors.Join(terminalservice.ErrDockerTerminalConditions, private)); got != terminalservice.ErrDockerTerminalConditions.Error() || !strings.Contains(got, "init") {
		t.Fatal("未返回固定运行条件说明")
	}
	for _, diagnostic := range []error{terminalservice.ErrDockerTerminalUnavailable, terminalservice.ErrDockerTerminalTimeout} {
		if got := terminalOpenErrorMessage(errors.Join(diagnostic, private)); got != diagnostic.Error() || strings.Contains(got, "init") {
			t.Fatal("启动失败或超时不应误报运行条件", got)
		}
	}
	if got := terminalOpenErrorMessage(private); got != "终端连接失败，请检查目标状态或联系管理员" {
		t.Fatal("内部错误泄露到界面")
	}
}
