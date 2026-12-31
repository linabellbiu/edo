package host

import (
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/sshclient"
)

const bandwidthTestOwner = "889ce2ce-2d11-49b4-9847-73fdcbfcb893"

func TestBandwidthSSHCommandValidation(t *testing.T) {
	for _, op := range []bandwidthOperation{
		{Action: "remove", Owner: bandwidthTestOwner},
		{Action: "apply", Interface: "en0", Kbps: 500},
		{Action: "apply", Interface: "en0", Owner: bandwidthTestOwner},
		{Action: "apply", Interface: "en0", Owner: bandwidthTestOwner, Kbps: 100, ExcludeCIDRs: []string{"10.0.0.0/8; uptime"}},
		{Action: "apply", Interface: "en0", Owner: bandwidthTestOwner, Kbps: 100, ExcludeCIDRs: []string{"::/0"}},
		{Action: "sample", Interface: "eth0; uptime"},
		{Action: "sample", Interface: "lo"},
		{Action: "sample", Interface: "../"},
		{Action: "sample", Interface: "eth0\n"},
		{Action: "shell"},
		{Action: "sample", expectedBootID: "not-a-uuid"},
	} {
		if cmd, input, err := op.command("root", sshclient.Bundle{}); err == nil || cmd != "" || input != nil {
			t.Fatalf("错误放行了操作 %+v", op)
		}
	}
	op := bandwidthOperation{Action: "apply", Interface: "ens2.100", Kbps: 2000, Owner: bandwidthTestOwner}
	login := sshclient.Bundle{UseSudo: true, Password: "fake-login-secret", SudoPassword: "fake-sudo-secret"}
	cmd, input, err := op.command("edo", login)
	if err != nil || !strings.HasPrefix(cmd, "sudo -S ") || strings.Contains(cmd, login.Password) || strings.Contains(cmd, login.SudoPassword) || input == nil {
		t.Fatal("提权命令携带凭据或缺少密码输入")
	}
	if data, err := io.ReadAll(input); err != nil || string(data) != login.SudoPassword+"\n" {
		t.Fatal("密码未通过独立标准输入传递")
	}
	op.Action = "sample"
	if cmd, input, err = op.command("edo", login); err != nil || strings.Contains(cmd, "sudo") || input != nil {
		t.Fatal("只读采样使用了提权凭据")
	}
	if sample, err := parseBandwidthResult(op, "ens2.100\t18446744073709551615\n"); err != nil || sample.Bytes != ^uint64(0) {
		t.Fatal("未能准确读取 64 位网卡计数器")
	}
	for _, invalid := range []string{"eth0\t2000\n", "ens2.100\t-1\n", "ens2.100\t1\n2\n", "ens2.100\t1", "ens2.100\t18446744073709551616\n"} {
		if _, err := parseBandwidthResult(op, invalid); err == nil {
			t.Fatalf("错误接受了采样响应 %q", invalid)
		}
	}
}

func TestBandwidthSSHChecksPinBeforeAuth(t *testing.T) {
	server := newPinnedSSHFixture(t, "success")
	keys, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{secrets: keys}
	h := model.Host{ID: "test", IsActive: true, Mode: model.HostModeSSH, SSHUsername: "edo", SSHHostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)}
	h.SSHCredentialCiphertext, err = s.encryptCredential(h.ID, &dockerengine.SSHBundle{UseSudo: true, Password: "test-password"})
	if err != nil {
		t.Fatal(err)
	}
	address, port, err := net.SplitHostPort(server.address)
	if err != nil {
		t.Fatal(err)
	}
	h.Address = address
	h.SSHPort, _ = strconv.Atoi(port)
	if _, err := s.runBandwidthSSH(t.Context(), h, bandwidthOperation{Action: "sample"}); err == nil || server.auth.Load() != 0 {
		t.Fatal("指纹变化后仍能发起认证")
	}
	h.SSHHostKeyFingerprint = server.fingerprint
	if _, err := s.runBandwidthSSH(t.Context(), h, bandwidthOperation{Action: "sample"}); !errors.Is(err, errBandwidthPrerequisite) || server.auth.Load() != 1 {
		t.Fatalf("未处理采样命令执行失败 %v", err)
	}
}

func TestBandwidthNetworkIdentity(t *testing.T) {
	const identity = bandwidthTestOwner + ":4026532020"
	for _, action := range []string{"sample", "probe"} {
		op := bandwidthOperation{Action: action, Interface: "eth0"}
		got, err := parseBandwidthResult(op, "eth0\t0\t"+identity+"\n")
		if err != nil || got.Identity != identity {
			t.Fatalf("未能校验网络身份 %+v %v", got, err)
		}
		for _, malformed := range []string{"", bandwidthTestOwner, bandwidthTestOwner + ":0", bandwidthTestOwner + ":1:2", "invalid:123", identity + "\nextra"} {
			if _, err := parseBandwidthResult(op, "eth0\t0\t"+malformed+"\n"); err == nil {
				t.Fatalf("接受了无效网络身份 %q", malformed)
			}
		}
	}
}

// 使用临时目录模拟 sysfs 和 /run。所有 tc 调用在子进程内替换，不触及测试宿主网络。
func TestBandwidthSSHShapingLifecycle(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"run", "eth0/statistics"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("eth0/statistics/tx_bytes", "123456\n")
	write("eth0/ifindex", "4\n")
	write("queue", "qdisc fq_codel 0: root\n")
	mock := `
uname() { echo Linux; }
ip() { echo 'default via 10.0.0.1 dev eth0'; }
id() { echo 0; }
flock() { :; }
tc() {
  case "$1 $2" in
    "qdisc show") cat queue;;
    "qdisc add") echo 'qdisc htb ed0: root' > queue;;
    "qdisc del") echo 'qdisc fq_codel 0: root' > queue; : > filters;;
    "class show") echo 'class htb ed0:1 root';;
    "class add"|"class change") echo "$*" >> rates;;
    "filter show") cat filters;;
    "filter add") [ ! -f force_failure ] || return 1; echo "$*" >> filters;;
    *) exit 98;;
  esac
}
`
	script := mock + strings.NewReplacer("/sys/class/net/", "./", "/run", "./run", "/proc/", "./proc/").Replace(bandwidthScript)
	run := func(action, owner, rate string, want int) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", script, "edo", action, "", owner, rate, "203.0.113.0/24")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		data, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
			t.Fatalf("操作 %s 期望退出码 %d, 实际 %v %s", action, want, err, data)
		}
		return string(data)
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if run("sample", "", "0", 0) != "eth0\t123456\n" || run("probe", bandwidthTestOwner, "0", 0) != "eth0\t0\n" {
		t.Fatal("未正确识别默认路由与网卡计数器")
	}
	// 指向其他服务器时，即使 SSH 登录成功也不能接管目标网卡。
	mismatch := exec.CommandContext(t.Context(), "/bin/sh", "-c", script, "edo", "apply", "eth0", bandwidthTestOwner, "500")
	mismatch.Dir, mismatch.Env = dir, []string{"PATH=/usr/bin:/bin", "EDO_EXPECTED_BOOT_ID=" + bandwidthTestOwner}
	if err := mismatch.Run(); err == nil || mismatch.ProcessState.ExitCode() != 45 || !errors.Is(bandwidthExitError(45), ErrBandwidthIdentity) {
		t.Fatal("校验部署主机身份失败时仍然执行了规则")
	}
	write("force_failure", "1")
	run("apply", bandwidthTestOwner, "500", 43)
	if !strings.Contains(read("queue"), "fq_codel") {
		t.Fatal("安装分类器失败后未回收本次队列")
	}
	if err := os.Remove(filepath.Join(dir, "force_failure")); err != nil {
		t.Fatal(err)
	}
	run("apply", bandwidthTestOwner, "500", 0)
	run("apply", bandwidthTestOwner, "1500", 0)
	filters := read("filters")
	for _, match := range []string{"ip dst 10.0.0.0/8 flowid ed0:0", "ip6 dst fc00::/7 flowid ed0:0", "ip dst 203.0.113.0/24 flowid ed0:0"} {
		if !strings.Contains(filters, match) {
			t.Fatalf("缺少放行规则 %s", match)
		}
	}
	if strings.Count(filters, "flowid ed0:1") != 2 || !strings.Contains(read("rates"), "class change dev eth0 parent ed0: classid ed0:1 htb rate 1500kbit") {
		t.Fatal("双栈出口未共享同一个限速类或未原地更新")
	}
	run("remove", "other", "0", 42)
	write("filters", filters+"external\n")
	run("remove", bandwidthTestOwner, "0", 42)
	write("filters", filters)
	run("remove", bandwidthTestOwner, "0", 0)
	run("remove", bandwidthTestOwner, "0", 0)
	write("queue", "qdisc htb ed0: root\n")
	run("remove", bandwidthTestOwner, "0", 42)
	write("queue", "qdisc mq 0: root\nqdisc cake 100: parent :1\n")
	run("probe", bandwidthTestOwner, "0", 42)
	run("apply", bandwidthTestOwner, "500", 42)
}
