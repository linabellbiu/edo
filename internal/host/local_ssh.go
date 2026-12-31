package host

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/netip"
	"os"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/sshclient"
)

func isBuiltinLocalHost(h model.Host) bool {
	return h.ID == model.BuiltinLocalHostID && h.Mode == model.HostModeLocal && h.IsBuiltin
}

// 启动工具在宿主机上识别地址，仅供首次填写。容器地址不参与推断，已保存的连接不会被环境变量改写。
func detectedHostAddress() string {
	ip, err := netip.ParseAddr(strings.TrimSpace(os.Getenv("EDO_HOST_ADDRESS")))
	if err != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" || ip.Is4In6() {
		return ""
	}
	return ip.String()
}

// 把一次性测试结果与调用者、原有授权和选择的本地能力绑定，防止并发改密后旧测试覆盖新连接。
type localSSHBinding struct {
	UserID, ProjectID string
	Credential        [32]byte
	Kinds             []model.HostCapabilityKind
}

func (s *Service) prepareLocalSSH(ctx context.Context, db *gorm.DB, h model.Host, input Input) (Input, error) {
	if !isBuiltinLocalHost(h) || input.BandwidthSSH == nil || !h.IsActive {
		return Input{}, ErrInvalidHost
	}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID == "" {
		return Input{}, ErrBandwidthPermission
	}
	if err := bandwidthAuthorized(ctx, db, scope.UserID, h.DepartmentID); err != nil {
		return Input{}, err
	}
	if !*input.BandwidthSSH {
		return Input{}, nil
	}
	local, err := normalizeLocalInput(input)
	if err != nil {
		return Input{}, err
	}
	if h.SSHCredentialCiphertext != "" {
		if !sshclient.ValidFingerprint(h.SSHHostKeyFingerprint) {
			return Input{}, ErrHostFingerprintRequired
		}
		input.pinnedFingerprint = h.SSHHostKeyFingerprint
	}
	if input.ReuseCredential && (h.SSHCredentialCiphertext == "" || strings.TrimSpace(input.Address) != h.Address ||
		input.SSHPort != h.SSHPort || strings.TrimSpace(input.SSHUsername) != h.SSHUsername) {
		return Input{}, ErrInvalidHost
	}
	// 仅以 SSH 连接测试核验登录和 sudo，不向主机新增部署能力或切换 Docker 端点。
	input.localSSH = &localSSHBinding{
		UserID: scope.UserID, ProjectID: scope.ProjectID, Kinds: local.CapabilityKinds,
		Credential: sha256.Sum256([]byte(h.SSHCredentialCiphertext)),
	}
	input.BandwidthSSH = nil
	input.CapabilityKinds = []model.HostCapabilityKind{model.HostCapabilitySSH}
	input.KubernetesClusterID = ""
	return s.prepareUpdateInput(&h, input)
}

func (s *Service) testLocalSSH(ctx context.Context, h model.Host, input Input) (result TestResult, err error) {
	defer func() {
		if err != nil {
			slog.WarnContext(ctx, "测试主机带宽 SSH 连接失败", "operation", "host_local_ssh_test", "host_id", h.ID, "err", err)
		}
	}()
	if input.BandwidthSSH == nil || !*input.BandwidthSSH {
		return TestResult{}, ErrInvalidHost
	}
	prepared, err := s.prepareLocalSSH(ctx, s.db.WithContext(ctx), h, input)
	if err != nil {
		return TestResult{}, err
	}
	return s.testRemoteInput(ctx, prepared, h.ID)
}

// 与启用策略共用主机行锁。只有明确配置或解除 SSH 连接时才更新这些字段。
func (s *Service) localSSHUpdates(ctx context.Context, tx *gorm.DB, existing model.Host, input Input, updates map[string]any) (err error) {
	defer func() {
		if err != nil {
			slog.WarnContext(ctx, "保存主机带宽 SSH 连接失败", "operation", "host_local_ssh_update", "host_id", existing.ID, "err", err)
		}
	}()
	var h model.Host
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&h, "uuid = ?", existing.ID).Error; err != nil {
		return err
	}
	prepared, err := s.prepareLocalSSH(ctx, tx, h, input)
	if err != nil {
		return err
	}
	if h.SSHCredentialCiphertext != existing.SSHCredentialCiphertext {
		return ErrHostTestRequired
	}
	if err = protectBandwidthHost(tx, h.ID); err != nil {
		return err
	}
	normalized, pin, ciphertext := Input{SSHPort: 22}, "", ""
	if *input.BandwidthSSH {
		var tested TestResult
		normalized, tested, err = s.consumeTest(prepared, h.ID)
		if err != nil {
			return err
		}
		pin = tested.Fingerprint
		ciphertext, err = s.encryptCredential(h.ID, normalized.SSH)
		if err != nil {
			return err
		}
	}
	updates["address"], updates["ssh_port"], updates["ssh_username"] = normalized.Address, normalized.SSHPort, normalized.SSHUsername
	updates["ssh_auth_type"], updates["ssh_credential_ciphertext"], updates["ssh_host_key_fingerprint"] = normalized.SSHAuthType, ciphertext, pin
	return nil
}
