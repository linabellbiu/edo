package host

import (
	"net/netip"
	"os"
	"strings"

	"edo/internal/model"
)

func isBuiltinLocalHost(h model.Host) bool {
	return h.ID == model.BuiltinLocalHostID && h.Mode == model.HostModeLocal && h.IsBuiltin
}

// 只展示启动工具在宿主机上识别的地址。没有可靠识别结果时不回退到容器或旧 SSH 的地址。
func detectedHostAddress() string {
	ip, err := netip.ParseAddr(strings.TrimSpace(os.Getenv("EDO_HOST_ADDRESS")))
	if err != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" || ip.Is4In6() {
		return ""
	}
	return ip.String()
}

// RedactLocalSSH 仅整理主机与主机组展示副本，不读取或修改旧版保存的登录凭据。
func (d *Detail) RedactLocalSSH() {
	if !isBuiltinLocalHost(d.Host) {
		return
	}
	d.Host.Address = detectedHostAddress()
	d.Host.SSHUsername, d.Host.SSHPort, d.Host.SSHAuthType = "", 0, ""
	d.Host.SSHCredentialCiphertext, d.Host.SSHHostKeyFingerprint = "", ""
	d.UseSudo = false
}
