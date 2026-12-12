package sshdeploy

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"edo/internal/sshclient"
)

func TestComposeSSHInputOnlyProbesAuthorizedDockerAndPrefersPasswordless(t *testing.T) {
	const body = "printf original\n"
	for _, tc := range []struct {
		name                 string
		compose, host, probe bool
	}{
		{"普通命令", false, true, false},
		{"主机未授权", true, false, false},
		{"免密可用", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			command, input, err := composeSSHInput(tc.compose, sshclient.Bundle{UseSudo: tc.host, Password: "fake-login"}, body, func() (bool, error) {
				calls++
				return true, nil
			})
			if err != nil || command != "sh -se" || (calls == 1) != tc.probe || calls > 1 {
				t.Fatalf("免密探测或脚本入口不符合要求: calls=%d err=%v", calls, err)
			}
			got, err := io.ReadAll(input)
			if err != nil || string(got) != body {
				t.Fatal("不应向脚本传递任何密码帧")
			}
		})
	}
	for _, tc := range []struct {
		password string
		err      error
	}{{"", nil}, {"first\nsecond", nil}, {"fake-login", errors.New("探测通道不可用")}} {
		command, input, err := composeSSHInput(true, sshclient.Bundle{UseSudo: true, Password: tc.password}, body, func() (bool, error) { return false, tc.err })
		if err == nil || command != "" || input != nil {
			t.Fatal("凭据或通道无效时应阻断执行")
		}
	}
}

func TestComposeSSHInputFramesPasswordAndKeepsUnprivilegedShell(t *testing.T) {
	// PATH 仅含测试目录中的伪 sudo 和 sh，不接触系统 sudo 或实际 Docker。
	const stub = `#!/bin/sh
[ -z "${edo_sudo_password+x}" ] || exit 80
case "$*" in
 "-S -p  -v")
   if [ "$mode" != changed ]; then
     IFS= read -r frame || exit 81
     printf '%s' "$frame"
     printf '%s' "$frame" >&2
     [ "$frame" = 'echo FRAME_MUST_NOT_RUN' ] || exit 82
     if IFS= read -r extra; then exit 83; fi
   fi
   [ "$mode" != denied ] || exit 84
   printf '%s\n' "$PPID" > stamp ;;
 "-n -- docker --version"|"-n docker compose version")
   [ "$mode" != revoked ] || exit 85
   IFS= read -r parent <stamp || exit 86
   [ "$PPID" = "$parent" ] || exit 87 ;;
 *) exit 88 ;;
esac
`
	const body = `[ -z "${edo_sudo_password+x}" ]
printf original
sudo -n docker compose version
printf done
`
	for _, mode := range []string{"password", "login", "changed", "denied", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.Symlink("/bin/sh", filepath.Join(directory, "sh")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "sudo"), []byte(stub), 0700); err != nil {
				t.Fatal(err)
			}
			bundle := sshclient.Bundle{UseSudo: true, SudoPassword: "echo FRAME_MUST_NOT_RUN", Password: "unused-login"}
			if mode == "login" {
				bundle.Password, bundle.SudoPassword = bundle.SudoPassword, ""
			}
			command, stdin, err := composeSSHInput(true, bundle, body, func() (bool, error) { return false, nil })
			if err != nil || strings.Contains(command, "FRAME_MUST_NOT_RUN") || strings.Contains(command, "unused-login") || strings.Contains(command, "-k") {
				t.Fatal("验证命令不能包含凭据或清除已有授权")
			}
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", command)
			cmd.Env = []string{"PATH=" + directory, "mode=" + mode}
			cmd.Dir, cmd.Stdin = directory, stdin
			output, err := cmd.CombinedOutput()
			if mode == "denied" || mode == "revoked" {
				if err == nil || cmd.ProcessState.ExitCode() != 78 || len(output) != 0 {
					t.Fatal("验证失败后不应执行脚本或回显认证信息")
				}
			} else if err != nil || string(output) != "originaldone" {
				t.Fatalf("脚本应以原用户执行且不输出密码帧: %v", err)
			}
		})
	}
}
