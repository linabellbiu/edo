package host

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/netip"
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
	ExcludeCIDRs             []string
	Kbps                     int
}

type bandwidthResult struct {
	Interface string
	Bytes     uint64
}

func validBandwidthDevice(name string) bool {
	return name != "lo" && bandwidthDevice.MatchString(name)
}

// 仅允许固定操作和经校验的结构化参数。脚本不从标准输入读取命令，避免免密或
// sudo 凭据缓存命中时把未消费的密码当作脚本。采样永远以登录用户身份执行。
func (op bandwidthOperation) command(username string, bundle sshclient.Bundle) (string, io.Reader, error) {
	switch op.Action {
	case "probe", "sample":
	case "apply", "remove":
		if op.Interface == "" || (op.Action == "apply" && op.Kbps <= 0) {
			return "", nil, errBandwidthPrerequisite
		}
	default:
		return "", nil, errBandwidthPrerequisite
	}
	if op.Interface != "" && !validBandwidthDevice(op.Interface) {
		return "", nil, errBandwidthPrerequisite
	}
	if op.Action == "sample" {
		op.Owner = ""
	} else {
		id, err := uuid.Parse(op.Owner)
		if err != nil || id == uuid.Nil || id.String() != op.Owner {
			return "", nil, errBandwidthPrerequisite
		}
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	args := []string{op.Action, op.Interface, op.Owner, strconv.Itoa(op.Kbps)}
	for _, cidr := range op.ExcludeCIDRs {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() {
			return "", nil, errBandwidthPrerequisite
		}
		args = append(args, prefix.Masked().String())
	}
	for i := range args {
		args[i] = quote(args[i])
	}
	command := "env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C /bin/sh -c " + quote(bandwidthScript) + " edo " + strings.Join(args, " ")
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
	name, count, ok := strings.Cut(strings.TrimSuffix(output, "\n"), "\t")
	n, err := strconv.ParseUint(count, 10, 64)
	if !ok || !strings.HasSuffix(output, "\n") || !validBandwidthDevice(name) ||
		(op.Interface != "" && name != op.Interface) || err != nil || (op.Action != "sample" && n != 0) {
		return bandwidthResult{}, errBandwidthPrerequisite
	}
	return bandwidthResult{Interface: name, Bytes: n}, nil
}

// runBandwidthSSH 只接受业务层已复核过范围、启用状态和 SSH 能力的目标。
// 调用方按操作和主机记录错误。远端输出可能含敏感信息，不回传到日志或客户端。
func (s *Service) runBandwidthSSH(ctx context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
	if h.Mode != model.HostModeSSH || !h.IsActive || h.IsBuiltin || !sshclient.ValidFingerprint(h.SSHHostKeyFingerprint) {
		return bandwidthResult{}, errBandwidthPrerequisite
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
			switch code := status.ExitStatus(); code {
			case 42:
				return bandwidthResult{}, fmt.Errorf("%w（退出码 %d）", errBandwidthConflict, code)
			case 1, 43, 126, 127:
				return bandwidthResult{}, fmt.Errorf("%w（退出码 %d）", errBandwidthPrerequisite, code)
			default:
				return bandwidthResult{}, fmt.Errorf("限速操作未完成（退出码 %d）", code)
			}
		}
		return bandwidthResult{}, err
	}
	if output.exceeded {
		return bandwidthResult{}, errBandwidthPrerequisite
	}
	return parseBandwidthResult(op, output.buffer.String())
}
