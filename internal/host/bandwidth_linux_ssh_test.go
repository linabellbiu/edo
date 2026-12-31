package host

import (
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/netip"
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

func TestBandwidthDetectSSH(t *testing.T) {
	op := bandwidthOperation{Action: "detect", Interface: "ens2.100"}
	login := sshclient.Bundle{UseSudo: true, Password: "test-password", SudoPassword: "test-sudo"}
	command, input, err := op.command("edo", login)
	if err != nil || !strings.HasPrefix(command, "env -i ") || input != nil || strings.Contains(command, login.Password) || strings.Contains(command, login.SudoPassword) {
		t.Fatal("识别网卡不应使用 sudo 或传递凭据")
	}
	for _, invalid := range []string{"eth0\t10.1.2.3\n", "ens2.100\n", "ens2.100\t10.1.2.3", "ens2.100\t10.1.2.3\t123\n",
		"ens2.100\t\nextra\n", "ens2.100\t::1\n", "ens2.100\t::ffff:192.0.2.1\n", "ens2.100\t127.0.0.1\n",
		"ens2.100\t0.0.0.0\n", "ens2.100\t224.0.0.1\n", "ens2.100\t10.10.256.3\n"} {
		if _, err := parseBandwidthResult(op, invalid); !errors.Is(err, errBandwidthPrerequisite) {
			t.Fatalf("错误接受了网卡识别响应 %q", invalid)
		}
	}
	s := &Service{}
	for _, h := range []model.Host{
		{ID: model.BuiltinLocalHostID, Mode: model.HostModeLocal, IsBuiltin: true, IsActive: true},
		{ID: model.BuiltinLocalHostID, Mode: model.HostModeSSH, IsBuiltin: true, IsActive: true},
		{ID: model.BuiltinLocalHostID, Mode: model.HostModeSSH, IsActive: true},
	} {
		if _, err = s.runBandwidthSSH(t.Context(), h, op); !errors.Is(err, ErrBandwidthTarget) {
			t.Fatal("不应为部署主机调用 SSH")
		}
	}
}

// 不提供真实网卡、tc 或可写状态目录，所有查询均由模拟 ip 命令响应。
func TestBandwidthDetectReadOnly(t *testing.T) {
	dir := t.TempDir()
	for _, dev := range []string{"eth0", "ens2.100"} {
		if err := os.Mkdir(filepath.Join(dir, dev), 0700); err != nil {
			t.Fatal(err)
		}
	}
	mock := `
uname() { echo Linux; }
ip() {
  case "$*" in
    "-4 route show default") printf '%s\n' "$ROUTES";;
    "-4 -o addr show dev ens2.100 scope global") printf '%s\n' "$ADDRESSES";;
    *) exit 99;;
  esac
}
id() { exit 97; }
tc() { exit 98; }
flock() { exit 97; }
`
	script := mock + strings.NewReplacer("/sys/class/net/", "./", "/run", "./run").Replace(bandwidthScript)
	const routes = "default via 10.1.2.1 dev eth0 proto dhcp src 10.1.2.3 metric 100\ndefault via 10.2.3.1 dev ens2.100"
	const addresses = "3: ens2.100 inet 10.2.3.4/24 scope global ens2.100\n3: ens2.100 inet 10.2.3.5/24 scope global secondary ens2.100"
	for _, tc := range []struct {
		name, device, routes, addresses, wantDev, wantIP string
	}{
		{"自动选默认出口", "", routes, "", "eth0", "10.1.2.3"},
		{"手选只取对应路由", "ens2.100", routes + " src 10.2.3.5", addresses, "ens2.100", "10.2.3.5"},
		{"无源地址取首个全局地址", "ens2.100", routes, addresses, "ens2.100", "10.2.3.4"},
		{"无默认路由仍能手选", "ens2.100", "", addresses, "ens2.100", "10.2.3.4"},
		{"无地址", "ens2.100", routes, "", "ens2.100", ""},
		{"无可用出口", "", "", "", "", ""},
		{"不存在的网卡", "eth7", routes, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := bandwidthOperation{Action: "detect", Interface: tc.device}
			args, err := op.arguments()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "/bin/sh", append([]string{"-c", script, "edo"}, args...)...)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=/usr/bin:/bin", "ROUTES=" + tc.routes, "ADDRESSES=" + tc.addresses}
			out, err := cmd.CombinedOutput()
			if tc.wantDev == "" {
				if err == nil || cmd.ProcessState.ExitCode() != 43 {
					t.Fatalf("无效网卡应拒绝操作，得到 %q %v", out, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := parseBandwidthResult(op, string(out))
			if err != nil || got.Interface != tc.wantDev || got.Address != tc.wantIP {
				t.Fatalf("网卡或地址错误 %v %+v", err, got)
			}
		})
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatal("识别网卡不应写入文件")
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

func TestBandwidthSSHShapingLifecycle(t *testing.T) {
	testBandwidthShapingLifecycle(t, false)
}

// 使用临时目录模拟 sysfs 和 /run。所有 tc 调用在子进程内替换，不触及测试宿主网络。
func testBandwidthShapingLifecycle(t *testing.T, local bool) {
	t.Helper()
	dir := t.TempDir()
	state := "run"
	if local {
		state = "run/edo-bandwidth/state"
	}
	for _, d := range []string{state, "eth0/statistics"} {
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
		if local {
			cmd.Env = append(cmd.Env, "EDO_BANDWIDTH_LOCAL=1")
		}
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
	write("force_failure", "1")
	run("apply", bandwidthTestOwner, "500", 43)
	if !strings.Contains(read("queue"), "fq_codel") {
		t.Fatal("安装分类器失败后未回收本次队列")
	}
	if err := os.Remove(filepath.Join(dir, "force_failure")); err != nil {
		t.Fatal(err)
	}
	run("apply", bandwidthTestOwner, "500", 0)
	marker := filepath.Join(state, "edo-bandwidth-eth0.owner")
	if !strings.HasPrefix(read(marker), bandwidthTestOwner+" 4 ready\n") {
		t.Fatal("规则未保存在对应的状态目录中")
	}
	run("apply", bandwidthTestOwner, "1500", 0)
	filters := read("filters")
	for _, match := range []string{"ip dst 10.0.0.0/8 flowid ed0:0", "ip6 dst fc00::/7 flowid ed0:0", "ip dst 203.0.113.0/24 flowid ed0:0"} {
		if !strings.Contains(filters, match) {
			t.Fatalf("缺少放行规则 %s", match)
		}
	}
	prefixes := bandwidthBypassCIDRs()
	if len(prefixes) != 14 || strings.Count(filters, "flowid ed0:0") != len(prefixes)+1 {
		t.Fatal("返回的内置网段与实际放行规则数不符")
	}
	for _, value := range prefixes {
		prefix, err := netip.ParsePrefix(value)
		if err != nil || prefix != prefix.Masked() || prefix.Bits() == 0 || strings.Count(filters, " dst "+value+" flowid ed0:0") != 1 {
			t.Fatalf("展示的网段未按原样放行 %s", value)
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
	if _, err := os.Stat(filepath.Join(dir, marker)); !os.IsNotExist(err) {
		t.Fatal("撤销后未删除归属记录")
	}
	write("queue", "qdisc htb ed0: root\n")
	run("remove", bandwidthTestOwner, "0", 42)
	write("queue", "qdisc mq 0: root\nqdisc cake 100: parent :1\n")
	run("probe", bandwidthTestOwner, "0", 42)
	run("apply", bandwidthTestOwner, "500", 42)
}
