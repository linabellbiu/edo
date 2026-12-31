package host

import (
	"errors"
	"testing"

	"edo/internal/model"
)

func TestDetectedHostAddressPrefill(t *testing.T) {
	for _, bad := range []string{"", "localhost", "127.0.0.1", "::1", "0.0.0.0", "169.254.169.254", "ff02::1", "::ffff:127.0.0.2", "192.0.2.1:22", "2001:db8::1%eth0"} {
		t.Setenv("EDO_HOST_ADDRESS", bad)
		if detectedHostAddress() != "" {
			t.Fatal("无效地址不可展示为宿主地址")
		}
	}
	for _, ip := range []string{"10.0.2.8", "192.0.2.31", "2001:db8::1"} {
		t.Setenv("EDO_HOST_ADDRESS", " "+ip+" ")
		if detectedHostAddress() != ip {
			t.Fatal("未识别合法宿主地址")
		}
	}
}

func TestLocalSSHCredentialsIgnored(t *testing.T) {
	t.Setenv("EDO_HOST_ADDRESS", "192.0.2.6")
	h := model.Host{ID: model.BuiltinLocalHostID, IsBuiltin: true, Mode: model.HostModeLocal, Address: "legacy.example", SSHUsername: "legacy", SSHPort: 2222, SSHAuthType: model.SSHAuthPassword, SSHCredentialCiphertext: "legacy-cipher", SSHHostKeyFingerprint: "legacy-pin"}
	detail := Detail{Host: h, UseSudo: true}
	s := NewService(nil, nil, nil, nil)
	s.decorateLocalDetail(&detail)
	if detail.Host.Address != "192.0.2.6" || detail.Host.SSHUsername != "" || detail.Host.SSHPort != 0 || detail.Host.SSHAuthType != "" || detail.Host.SSHCredentialCiphertext != "" || detail.Host.SSHHostKeyFingerprint != "" || detail.UseSudo {
		t.Fatal("内置主机详情仍带有旧 SSH 信息")
	}
	if _, err := s.decryptCredential(&h); !errors.Is(err, ErrBuiltinHost) {
		t.Fatal("不应尝试解密内置主机旧凭据")
	}
	h.ID, h.IsBuiltin, h.Mode = "ssh-host", false, model.HostModeSSH
	remote := Detail{Host: h, UseSudo: true}
	remote.RedactLocalSSH()
	if remote.Host != h || !remote.UseSudo {
		t.Fatal("远程主机信息不应变化")
	}
}
