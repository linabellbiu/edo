package host

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"edo/internal/database"
	"edo/internal/model"
)

func TestDetectedHostAddressPrefill(t *testing.T) {
	for _, bad := range []string{"", "localhost", "127.0.0.1", "::1", "0.0.0.0", "169.254.169.254", "ff02::1", "::ffff:127.0.0.2", "192.0.2.1:22", "2001:db8::1%eth0"} {
		t.Setenv("EDO_HOST_ADDRESS", bad)
		if detectedHostAddress() != "" {
			t.Fatal("无效地址不可用作 SSH 预填")
		}
	}
	for _, ip := range []string{"10.0.2.8", "192.0.2.31", "2001:db8::1"} {
		t.Setenv("EDO_HOST_ADDRESS", " "+ip+" ")
		if detectedHostAddress() != ip {
			t.Fatal("未识别合法宿主地址")
		}
	}
}

func TestLocalSSHConnectionBinding(t *testing.T) {
	_, db, keys := newHostTestService(t)
	probe := &recordingDockerProbe{fingerprint: "SHA256:" + strings.Repeat("A", 43)}
	s := NewService(db, keys, probe, nil)
	newActor := func(name string) database.DepartmentScope {
		actor := model.User{ID: uuid.NewString(), Username: name, IsActive: true, IsSuperuser: true, DepartmentID: database.DefaultDepartmentID}
		if err := db.Create(&actor).Error; err != nil {
			t.Fatal(err)
		}
		return database.DepartmentScope{DepartmentID: actor.DepartmentID, UserID: actor.ID, AllDepartments: true}
	}
	ctx := database.WithDepartmentScope(t.Context(), newActor("host-ssh-a"))
	other := database.WithDepartmentScope(t.Context(), newActor("host-ssh-b"))
	id := model.BuiltinLocalHostID
	in := hostTestInput()
	in.BandwidthSSH = new(true)
	in.Address = "192.0.2.41"
	in.CapabilityKinds = nil
	in.KubernetesClusterID = ""
	verify := func(in Input) Input {
		t.Helper()
		result, err := s.TestExisting(ctx, id, in)
		if err != nil || result.Token == "" || result.DockerVersion != "" {
			t.Fatalf("带宽连接测试失败 %v", err)
		}
		in.TestToken = result.Token
		return in
	}
	if _, err := s.TestExisting(t.Context(), id, in); !errors.Is(err, ErrBandwidthPermission) {
		t.Fatal("未检查授权上下文")
	}
	if _, err := s.Update(other, id, verify(in)); !errors.Is(err, ErrHostTestRequired) {
		t.Fatal("测试令牌未绑定操作人")
	}
	modified := verify(in)
	modified.CapabilityKinds = []model.HostCapabilityKind{model.HostCapabilityDocker}
	if _, err := s.Update(ctx, id, modified); !errors.Is(err, ErrHostTestRequired) {
		t.Fatal("测试后可替换本地能力")
	}
	first, stale := verify(in), verify(in)
	saved, err := s.Update(ctx, id, first)
	if err != nil || !saved.UseSudo || !isBuiltinLocalHost(saved.Host) || len(saved.Capabilities) != 0 {
		t.Fatalf("保存不应启用远程执行 %v", err)
	}
	if _, err = s.Update(ctx, id, stale); !errors.Is(err, ErrHostTestRequired) {
		t.Fatal("并发连接修改未使原测试失效")
	}
	reuse := in
	reuse.ReuseCredential = true
	reuse.SSH = nil
	reuse.UseSudo = new(false)
	for _, change := range []func(*Input){func(v *Input) { v.Address = "192.0.2.42" }, func(v *Input) { v.SSHUsername = "root" }, func(v *Input) { v.SSHPort++ }} {
		tampered := reuse
		change(&tampered)
		if _, err = s.TestExisting(ctx, id, tampered); !errors.Is(err, ErrInvalidHost) {
			t.Fatal("变更目标不应复用凭据")
		}
	}
	verified := verify(reuse)
	if probe.input.SSHHostKeyFingerprint != probe.fingerprint || probe.input.SSH.Password != in.SSH.Password || probe.input.SSH.UseSudo {
		t.Fatal("未固定登录身份或提权选项")
	}
	if saved, err = s.Update(ctx, id, verified); err != nil || saved.UseSudo {
		t.Fatalf("关闭提权失败 %v", err)
	}
	probe.fingerprint = "SHA256:" + strings.Repeat("B", 43)
	if _, err = s.TestExisting(ctx, id, in); !errors.Is(err, ErrHostFingerprintRequired) {
		t.Fatal("显式换密也必须验证主机指纹")
	}
}
