package sshdeploy

import (
	"context"
	"errors"
	"io"
	"strings"

	"golang.org/x/crypto/ssh"

	"edo/internal/sshclient"
)

// 只验证 Docker 命令的授权，不连接守护进程。通道异常不能触发密码回退。
const composeSudoProbe = "sudo -n -- docker --version"

var ErrComposeDockerSudo = errors.New("无法使用主机的 sudo 授权执行 Docker，请检查主机设置及执行权限")

func probeComposeDockerSudo(ctx context.Context, client *ssh.Client) (bool, error) {
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	probe, err := client.NewSession()
	if err != nil {
		return false, err
	}
	defer probe.Close()
	err = probe.Run(composeSudoProbe)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) && exit.ExitStatus() == 1 {
		return false, nil
	}
	return err == nil, err
}

// 首行只交给验证进程。即使免密状态在探测后改变，脚本也不能读到此帧。
// exec 保留 sudo 时间戳对应的父进程，脚本仍由原 SSH 用户执行。
const composeSudoCommand = `sh -c '
{
 set +ax
 unset edo_sudo_password
 IFS= read -r edo_sudo_password || exit 70
 printf "%s\n" "$edo_sudo_password" | sudo -S -p "" -v
 edo_status=$?
 unset edo_sudo_password
 [ "$edo_status" -eq 0 ] && ` + composeSudoProbe + ` </dev/null || exit 78
} >/dev/null 2>&1
exec sh -se'`

func composeSSHInput(enabled bool, bundle sshclient.Bundle, body string, probe func() (bool, error)) (string, io.Reader, error) {
	script := strings.NewReader(body)
	if !enabled || !bundle.UseSudo {
		return "sh -se", script, nil
	}
	passwordless, err := probe()
	if err != nil {
		return "", nil, err
	}
	if passwordless {
		return "sh -se", script, nil
	}
	password := bundle.SudoPassword
	if password == "" {
		password = bundle.Password
	}
	if password == "" || strings.ContainsAny(password, "\r\n\x00") {
		return "", nil, ErrComposeDockerSudo
	}
	return composeSudoCommand, io.MultiReader(strings.NewReader(password), strings.NewReader("\n"), script), nil
}
