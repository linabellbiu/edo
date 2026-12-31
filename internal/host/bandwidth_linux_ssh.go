package host

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"edo/internal/model"
	"edo/internal/sshclient"
)

var (
	errBandwidthConflict     = errors.New("所选网卡已有其他流量控制策略，请先核对")
	errBandwidthPrerequisite = errors.New("请检查主机系统、网卡、限速工具和运行权限")
)

//go:embed bandwidth_tc.sh
var bandwidthScript string

type bandwidthOperation struct {
	Action, Interface, Owner string
	expectedBootID           string
	ExcludeCIDRs             []string
	Kbps                     int
}

type bandwidthResult struct {
	Interface string
	Bytes     uint64
	Identity  string
}

func validBandwidthDevice(name string) bool {
	return name != "lo" && bandwidthDevice.MatchString(name)
}

// 所有主机复用相同的 SSH 操作与参数校验。
func (op bandwidthOperation) arguments() ([]string, error) {
	switch op.Action {
	case "probe", "sample":
	case "apply", "remove":
		if op.Interface == "" || (op.Action == "apply" && op.Kbps < bandwidthMinKbps) {
			return nil, errBandwidthPrerequisite
		}
	default:
		return nil, errBandwidthPrerequisite
	}
	if op.Kbps < 0 || op.Kbps > 100_000_000 || len(op.ExcludeCIDRs) > 16 || (op.Interface != "" && !validBandwidthDevice(op.Interface)) {
		return nil, errBandwidthPrerequisite
	}
	if op.Action != "sample" || op.Owner != "" {
		id, err := uuid.Parse(op.Owner)
		if err != nil || id == uuid.Nil || id.String() != op.Owner {
			return nil, errBandwidthPrerequisite
		}
	}
	if op.Action == "sample" {
		op.Owner = ""
	}
	args := []string{op.Action, op.Interface, op.Owner, strconv.Itoa(op.Kbps)}
	for _, cidr := range op.ExcludeCIDRs {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() || prefix != prefix.Masked() {
			return nil, errBandwidthPrerequisite
		}
		args = append(args, prefix.String())
	}
	return args, nil
}

// 脚本不从标准输入读取命令，避免免密或 sudo 凭据缓存命中时把未消费的密码
// 当作脚本。采样永远以登录用户身份执行。
func (op bandwidthOperation) command(username string, bundle sshclient.Bundle) (string, io.Reader, error) {
	args, err := op.arguments()
	if err != nil {
		return "", nil, err
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	for i := range args {
		args[i] = quote(args[i])
	}
	env := "env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C"
	if op.expectedBootID != "" {
		id, parseErr := uuid.Parse(op.expectedBootID)
		if parseErr != nil || id == uuid.Nil || id.String() != op.expectedBootID {
			return "", nil, ErrBandwidthIdentity
		}
		env += " EDO_EXPECTED_BOOT_ID=" + quote(op.expectedBootID)
	}
	command := env + " /bin/sh -c " + quote(bandwidthScript) + " edo " + strings.Join(args, " ")
	if op.Action == "sample" || username == "root" || !bundle.UseSudo {
		return command, nil, nil
	}
	password := bundle.SudoPassword
	if password == "" {
		password = bundle.Password
	}
	if password == "" {
		return "sudo -n -- " + command, nil, nil
	}
	if strings.ContainsAny(password, "\r\n\x00") {
		return "", nil, errBandwidthPrerequisite
	}
	return "sudo -S -p '' -- " + command, strings.NewReader(password + "\n"), nil
}

func parseBandwidthResult(op bandwidthOperation, output string) (bandwidthResult, error) {
	name, rest, ok := strings.Cut(strings.TrimSuffix(output, "\n"), "\t")
	count, identity, hasIdentity := strings.Cut(rest, "\t")
	n, err := strconv.ParseUint(count, 10, 64)
	result := bandwidthResult{Interface: name, Bytes: n, Identity: identity}
	if !ok || !strings.HasSuffix(output, "\n") || err != nil || (hasIdentity && identity == "") || !result.validFor(op) {
		return bandwidthResult{}, errBandwidthPrerequisite
	}
	return result, nil
}

func (result bandwidthResult) validFor(op bandwidthOperation) bool {
	if !validBandwidthDevice(result.Interface) || (op.Interface != "" && result.Interface != op.Interface) || (op.Action != "sample" && result.Bytes != 0) {
		return false
	}
	if result.Identity == "" {
		return true
	}
	boot, inode, ok := strings.Cut(result.Identity, ":")
	id, parseErr := uuid.Parse(boot)
	ns, err := strconv.ParseUint(inode, 10, 64)
	return (op.Action == "sample" || op.Action == "probe") && ok && parseErr == nil && id != uuid.Nil && id.String() == boot && err == nil && ns > 0 && strconv.FormatUint(ns, 10) == inode
}

func bandwidthExitError(code int) error {
	switch code {
	case 45:
		return ErrBandwidthIdentity
	case 42:
		return fmt.Errorf("%w（退出码 %d）", errBandwidthConflict, code)
	case 1, 43, 126, 127:
		return fmt.Errorf("%w（退出码 %d）", errBandwidthPrerequisite, code)
	default:
		return fmt.Errorf("限速操作未完成（退出码 %d）", code)
	}
}

// runBandwidthSSH 只接受业务层已复核过范围、启用状态和 SSH 能力的目标。
// 调用方按操作和主机记录错误。远端输出可能含敏感信息，不回传到日志或客户端。
func (s *Service) runBandwidthSSH(ctx context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
	if !h.IsActive || !sshclient.ValidFingerprint(h.SSHHostKeyFingerprint) || h.SSHCredentialCiphertext == "" {
		return bandwidthResult{}, ErrBandwidthSSH
	}
	if isBuiltinLocalHost(h) {
		// Linux 容器与宿主共享本次内核启动标识，地址变化或手动填错时不能修改另一台主机。
		boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return bandwidthResult{}, errors.Join(ErrBandwidthIdentity, err)
		}
		op.expectedBootID = strings.TrimSpace(string(boot))
		if op.expectedBootID == "" {
			return bandwidthResult{}, ErrBandwidthIdentity
		}
	} else if h.Mode != model.HostModeSSH || h.IsBuiltin {
		return bandwidthResult{}, ErrBandwidthTarget
	}
	credential, err := s.decryptCredential(&h)
	if err != nil {
		return bandwidthResult{}, err
	}
	bundle := sshclient.Bundle(*credential)
	command, input, err := op.command(h.SSHUsername, bundle)
	if err != nil {
		return bandwidthResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, resourceTimeout)
	defer cancel()
	endpoint := dockerHostURL(Input{Address: h.Address, SSHPort: h.SSHPort, SSHUsername: h.SSHUsername})
	connector, err := sshclient.NewConnector(endpoint, bundle, h.SSHHostKeyFingerprint, resourceTimeout)
	if err != nil {
		return bandwidthResult{}, err
	}
	client, err := connector.ConnectPinned(ctx)
	if err != nil {
		return bandwidthResult{}, err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	session, err := client.NewSession()
	if err != nil {
		return bandwidthResult{}, err
	}
	defer session.Close()
	output := &resourceOutput{limit: 128, abort: func() { _ = client.Close() }}
	session.Stdin, session.Stdout, session.Stderr = input, output, io.Discard
	err = session.Run(command)
	if ctx.Err() != nil {
		return bandwidthResult{}, ctx.Err()
	}
	if err != nil {
		if status, ok := errors.AsType[*ssh.ExitError](err); ok {
			return bandwidthResult{}, bandwidthExitError(status.ExitStatus())
		}
		return bandwidthResult{}, err
	}
	if output.exceeded {
		return bandwidthResult{}, errBandwidthPrerequisite
	}
	return parseBandwidthResult(op, output.buffer.String())
}
