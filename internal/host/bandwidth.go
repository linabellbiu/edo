package host

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

var (
	ErrBandwidthInput       = errors.New("请检查带宽名称、速率、主机和网卡设置")
	ErrBandwidthTarget      = errors.New("请选择已启用、连接可用且不重复的主机")
	ErrBandwidthOccupied    = errors.New("主机已关联带宽，请先在原带宽中解除关联")
	ErrBandwidthVersion     = errors.New("策略已变更，请刷新后再操作")
	ErrBandwidthTopology    = errors.New("切换限速方式、更换优先主机、网卡或免限速网段前，请先切回不限速并等待撤销完成")
	ErrBandwidthProbe       = errors.New("无法核验主机，请检查连接、网卡选择和系统支持后重试")
	ErrBandwidthExisting    = errors.New("检测到其他流控规则，已保留原配置，请先核对限速主机")
	ErrBandwidthSSH         = errors.New("请先为所选主机配置并验证 SSH 连接")
	ErrBandwidthExecutor    = errors.New("本机带宽服务不可用，请检查 Linux 部署的服务状态")
	ErrBandwidthDetect      = errors.New("无法识别出口网卡，请检查主机连接或手动指定网卡后重试")
	ErrBandwidthReadOnly    = errors.New("此主机仅支持网卡预览，启用限速需要 Linux 主机")
	errBandwidthLegacy      = errors.New("请先在旧版本中停用这条带宽策略，确认撤销后再升级")
	ErrBandwidthTools       = errors.New("限速主机缺少必要工具或管理权限，请检查后重试")
	ErrBandwidthPermission  = errors.New("带宽管理授权已失效，请重新核对权限")
	ErrBandwidthUnavailable = errors.New("暂时无法处理带宽策略，请稍后重试")
	bandwidthDevice         = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)
)

const (
	bandwidthMinKbps = 100
	bandwidthShared  = "shared"
	bandwidthFixed   = "fixed"
)

type BandwidthMember struct {
	HostID      string `json:"host_id"`
	Priority    bool   `json:"priority"`
	SampledKbps *int   `json:"sampled_kbps,omitempty"`
	Interface   string `json:"interface"`
	MaxMbps     int    `json:"max_mbps"`
	MinKbps     int    `json:"min_kbps,omitempty"`
	AppliedKbps int    `json:"applied_kbps"`
	State       string `json:"state"`
	Message     string `json:"message"`
}

// 未设置的主机和已有策略沿用原来的 100 Kbps。
func (m BandwidthMember) minimumKbps() int {
	if m.MinKbps == 0 {
		return bandwidthMinKbps
	}
	return m.MinKbps
}

type BandwidthInput struct {
	Mode         string            `json:"mode"`
	Version      string            `json:"version"`
	Enabled      bool              `json:"enabled"`
	TotalMbps    int               `json:"total_mbps"`
	ReserveMbps  int               `json:"reserve_mbps"`
	MarginMbps   int               `json:"margin_mbps"`
	Interface    string            `json:"interface"`
	ExcludeCIDRs []string          `json:"exclude_cidrs"`
	Members      []BandwidthMember `json:"members"`
}

type BandwidthCandidate struct {
	PrimaryID string `json:"primary_id"`
	Transport string `json:"transport"`
	Address   string `json:"address,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
}

type BandwidthView struct {
	BandwidthInput
	PrimaryID   string               `json:"primary_id"`
	PrimaryKbps *int                 `json:"primary_kbps"`
	SampledAt   *time.Time           `json:"sampled_at"`
	State       string               `json:"state"`
	Message     string               `json:"message"`
	AppliedKbps int                  `json:"applied_kbps"`
	Candidates  []BandwidthCandidate `json:"candidates"`
}

type bandwidthRecord struct {
	BandwidthView
	PoolName   string            `json:"pool_name,omitempty"`
	Counters   map[string]uint64 `json:"counters,omitempty"`
	Unassigned bandwidthShare    `json:"unassigned,omitzero"`
	Bytes      uint64
	VerifiedAt *time.Time
}

// 移除时只记录不再分配的基础额度和权重，不保留已移除主机的身份或采样计数。
type bandwidthShare struct {
	FixedKbps  int   `json:"fixed_kbps"`
	WeightKbps int64 `json:"weight_kbps"`
}

func (p *BandwidthInput) normalize(primary string) error {
	validInterface := func(name string) bool { return name == "" || validBandwidthDevice(name) }
	if p.TotalMbps < 1 || p.TotalMbps > 100000 || !validInterface(p.Interface) || len(p.ExcludeCIDRs) > 16 {
		return ErrBandwidthInput
	}
	// 没有 mode 的存量策略和旧客户端都沿用原来的共享预算。
	switch p.Mode {
	case "", bandwidthShared:
		p.Mode = bandwidthShared
		if p.ReserveMbps < 1 || p.ReserveMbps >= p.TotalMbps ||
			p.MarginMbps < 0 || p.MarginMbps >= p.TotalMbps-p.ReserveMbps || len(p.Members) < 1 || len(p.Members) > 16 ||
			(p.TotalMbps-p.ReserveMbps-p.MarginMbps)*1000 < len(p.Members)*bandwidthMinKbps {
			return ErrBandwidthInput
		}
	case bandwidthFixed:
		if len(p.Members) != 0 || p.ReserveMbps != 0 || p.MarginMbps != 0 {
			return ErrBandwidthInput
		}
		p.Members = []BandwidthMember{}
	default:
		return ErrBandwidthInput
	}
	if err := p.normalizeBypass(); err != nil {
		return err
	}
	return p.normalizeLegacyMembers(primary)
}

func (p *BandwidthInput) normalizeBypass() error {
	if len(p.ExcludeCIDRs) > 16 {
		return ErrBandwidthInput
	}
	if p.ExcludeCIDRs == nil {
		p.ExcludeCIDRs = []string{}
	}
	for i, cidr := range p.ExcludeCIDRs {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() || prefix != prefix.Masked() {
			return ErrBandwidthInput
		}
		p.ExcludeCIDRs[i] = prefix.String()
	}
	slices.Sort(p.ExcludeCIDRs)
	p.ExcludeCIDRs = slices.Compact(p.ExcludeCIDRs)
	return nil
}

func (p *BandwidthInput) normalizeLegacyMembers(primary string) error {
	ids := map[string]bool{primary: true}
	for i, m := range p.Members {
		if ids[m.HostID] || m.HostID == "" || len(m.HostID) > 36 || (m.Interface != "" && !validBandwidthDevice(m.Interface)) || m.MaxMbps < 1 || m.MaxMbps > p.TotalMbps {
			return ErrBandwidthInput
		}
		ids[m.HostID] = true
		// 运行值只能来自控制器已确认的执行结果。
		p.Members[i] = BandwidthMember{HostID: m.HostID, Interface: m.Interface, MaxMbps: m.MaxMbps, State: "pending"}
	}
	return nil
}

func (p BandwidthInput) ids(primary string) []string {
	ids := make([]string, 0, len(p.Members)+1)
	if !p.isPool() {
		ids = append(ids, primary)
	}
	for _, m := range p.Members {
		ids = append(ids, m.HostID)
	}
	return ids
}

func (p BandwidthInput) sameTargets(old BandwidthInput) bool {
	return p.Mode == old.Mode && p.Interface == old.Interface && slices.Equal(p.ExcludeCIDRs, old.ExcludeCIDRs) &&
		slices.EqualFunc(p.Members, old.Members, func(a, b BandwidthMember) bool { return a.HostID == b.HostID && a.Interface == b.Interface })
}

func bandwidthHosts(db *gorm.DB) *gorm.DB {
	// 只在连接层判定可用的执行通道。可选角色、速率和策略权限与通道无关。
	return db.Model(&model.Host{}).Where("is_active").Where(`(
		(uuid = ? AND mode = ? AND is_builtin)
		OR (mode = ? AND NOT is_builtin AND ssh_host_key_fingerprint <> '' AND ssh_credential_ciphertext <> ''
		AND EXISTS (SELECT 1 FROM host_capabilities hc WHERE hc.host_id = hosts.uuid AND hc.kind = ?))
	)`, model.BuiltinLocalHostID, model.HostModeLocal, model.HostModeSSH, model.HostCapabilitySSH)
}

const bandwidthListColumns = "uuid, name, mode, is_builtin"

func bandwidthTransport(h model.Host) string {
	if isBuiltinLocalHost(h) {
		return "local"
	}
	return "ssh"
}

func bandwidthPin(h model.Host) string {
	if isBuiltinLocalHost(h) {
		// 沿用本机服务原有的策略标识，不用旧 SSH 指纹接管规则。
		return "executor:" + h.ID
	}
	return h.SSHHostKeyFingerprint
}

func bandwidthChoice(h model.Host, primary string) BandwidthCandidate {
	return BandwidthCandidate{ID: h.ID, Name: h.Name, PrimaryID: primary, Transport: bandwidthTransport(h), Address: h.Address}
}

// BandwidthHosts 仅提供关联需要的列，不返回登录凭据、指纹或普通主机操作能力。
func (s *Service) BandwidthHosts(ctx context.Context) ([]BandwidthCandidate, error) {
	db, err := authorizedBandwidthDB(ctx, s.db, "")
	if err != nil {
		return nil, bandwidthError(ctx, "", "host_bandwidth_directory", err)
	}
	var hosts []model.Host
	if err := bandwidthHosts(db).Select(bandwidthListColumns + ", address").Order("name, uuid").Find(&hosts).Error; err != nil {
		return nil, bandwidthError(ctx, "", "host_bandwidth_list", err)
	}
	out := make([]BandwidthCandidate, 0, len(hosts))
	if len(hosts) == 0 {
		return out, nil
	}
	ids := make([]string, len(hosts))
	for i, h := range hosts {
		ids[i] = h.ID
	}
	var bindings []model.HostBandwidthBinding
	if err := db.Select("host_id, primary_id").Where("host_id IN ?", ids).Find(&bindings).Error; err != nil {
		return nil, bandwidthError(ctx, "", "host_bandwidth_bindings", err)
	}
	parents := make(map[string]string, len(bindings))
	for _, binding := range bindings {
		parents[binding.HostID] = binding.PrimaryID
	}
	for _, h := range hosts {
		if isBuiltinLocalHost(h) {
			h.Address = detectedHostAddress()
		}
		out = append(out, bandwidthChoice(h, parents[h.ID]))
	}
	return out, nil
}

// 目标逐台验证，同一台主机不能通过不同记录重复参与限速。
func bandwidthTargets(db *gorm.DB, ids []string, lock bool) (map[string]model.Host, error) {
	var hosts []model.Host
	q := bandwidthHosts(db).Where("uuid IN ?", ids).Order("uuid")
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Find(&hosts).Error; err != nil {
		return nil, err
	}
	if len(hosts) != len(ids) || len(hosts) == 0 {
		return nil, ErrBandwidthTarget
	}
	result := make(map[string]model.Host, len(hosts))
	pins := map[string]bool{}
	for _, h := range hosts {
		pin := bandwidthPin(h)
		if pins[pin] {
			return nil, ErrBandwidthTarget
		}
		result[h.ID] = h
		pins[pin] = true
	}
	return result, nil
}

func readBandwidth(db *gorm.DB, primary string, lock bool) (model.HostBandwidthPolicy, bandwidthRecord, error) {
	var row model.HostBandwidthPolicy
	var data bandwidthRecord
	// 对旧策略优先读取仍在调度的记录，避免主机转移后遗失待撤销的规则。
	q := db.Where("primary_id = ?", primary).Order("next_check IS NULL, id DESC")
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Limit(1).Find(&row).Error; err != nil {
		return row, data, err
	}
	if row.RowID == 0 {
		data.BandwidthView = BandwidthView{PrimaryID: primary, State: "disabled", BandwidthInput: BandwidthInput{Mode: bandwidthShared, TotalMbps: 20, ReserveMbps: 10, MarginMbps: 1, ExcludeCIDRs: []string{}, Members: []BandwidthMember{}}}
		return row, data, nil
	}
	return decodeBandwidth(row, primary)
}

func decodeBandwidth(row model.HostBandwidthPolicy, primary string) (model.HostBandwidthPolicy, bandwidthRecord, error) {
	var data bandwidthRecord
	if err := json.Unmarshal([]byte(row.Data), &data); err != nil {
		return row, data, err
	}
	if data.Mode == "" {
		data.Mode = bandwidthShared
	}
	if data.PrimaryID != primary || (data.isPool() && (row.ID != primary || data.PoolName == "")) || (!data.isPool() && data.Mode != bandwidthShared && data.Mode != bandwidthFixed) {
		return row, data, ErrBandwidthTarget
	}
	return row, data, nil
}

func (s *Service) Bandwidth(ctx context.Context, id string) (*BandwidthView, error) {
	view, err := s.readBandwidthView(ctx, id)
	if err != nil {
		return nil, bandwidthError(ctx, id, "host_bandwidth_read", err)
	}
	return view, nil
}

func (s *Service) readBandwidthView(ctx context.Context, id string) (*BandwidthView, error) {
	db, err := authorizedBandwidthDB(ctx, s.db, "")
	if err != nil {
		return nil, err
	}
	_, err = bandwidthTargets(db, []string{id}, false)
	if err != nil {
		return nil, err
	}
	var binding model.HostBandwidthBinding
	if err = db.Where("host_id = ?", id).Limit(1).Find(&binding).Error; err != nil {
		return nil, err
	}
	primary := id
	if binding.PrimaryID != "" {
		primary = binding.PrimaryID
	}
	row, data, err := readBandwidth(db, primary, false)
	if err != nil {
		return nil, err
	}
	if data.isPool() {
		return nil, ErrBandwidthOccupied
	}
	view := data.BandwidthView
	var candidates []model.Host
	if err = bandwidthHosts(db).
		Where("NOT EXISTS (SELECT 1 FROM host_bandwidth_bindings b WHERE b.primary_id <> ? AND (b.host_id = hosts.uuid OR (NOT hosts.is_builtin AND b.fingerprint = hosts.ssh_host_key_fingerprint)))", primary).
		Select(bandwidthListColumns).Order("name,uuid").Find(&candidates).Error; err != nil {
		return nil, err
	}
	visible := map[string]bool{}
	for _, h := range candidates {
		visible[h.ID] = true
		view.Candidates = append(view.Candidates, bandwidthChoice(h, ""))
	}
	if !visible[primary] || !visible[id] {
		return nil, ErrBandwidthTarget
	}
	// 旧草稿中可能包含已删除或不再具备可用连接的成员。
	retained := make([]BandwidthMember, 0, len(view.Members))
	for _, m := range view.Members {
		if visible[m.HostID] {
			retained = append(retained, m)
		} else if row.NextCheck != nil {
			return nil, ErrBandwidthTarget
		}
	}
	view.Members = retained

	if row.NextCheck != nil && time.Since(*row.NextCheck) > 30*time.Second && view.Enabled {
		view.State, view.Message = "degraded", "调度已延迟，当前显示上次确认的限速值"
	}
	return &view, nil
}

func bandwidthError(ctx context.Context, id, operation string, err error) error {
	slog.WarnContext(ctx, "主机带宽管理操作失败", "operation", operation, "host_id", id, "err", err)
	switch {
	case errors.Is(err, gorm.ErrDuplicatedKey):
		return ErrBandwidthOccupied
	case errors.Is(err, errBandwidthConflict):
		return ErrBandwidthExisting
	case errors.Is(err, ErrBandwidthSSH):
		return ErrBandwidthSSH
	case errors.Is(err, ErrBandwidthExecutor):
		return ErrBandwidthExecutor
	case errors.Is(err, ErrBandwidthReadOnly):
		return ErrBandwidthReadOnly
	case errors.Is(err, errBandwidthLegacy):
		return errBandwidthLegacy
	case errors.Is(err, errBandwidthPrerequisite):
		return ErrBandwidthTools
	}
	for _, known := range []error{ErrBandwidthTarget, ErrBandwidthOccupied, ErrBandwidthVersion, ErrBandwidthTopology, ErrBandwidthInput, ErrBandwidthProbe, ErrBandwidthPermission, ErrBandwidthDetect, ErrBandwidthName, ErrBandwidthQuota, ErrBandwidthPriority, ErrBandwidthMinimum, ErrBandwidthMinimumTotal, ErrBandwidthNotEmpty, ErrBandwidthRemoving, ErrBandwidthLastPriority, ErrBandwidthPoolMissing} {
		if errors.Is(err, known) {
			return known
		}
	}
	return ErrBandwidthUnavailable
}

// 带宽是独立的平台资源。只有实时复核专属授权后，才为本次带宽操作创建全局查询。
// 不修改请求本身的范围，主机详情、终端、部署等操作仍使用各自的权限与资源范围。
func authorizedBandwidthDB(ctx context.Context, db *gorm.DB, actor string) (*gorm.DB, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if actor == "" {
		actor = scope.UserID
	}
	if actor == "" || scope.UserID != "" && scope.UserID != actor {
		return nil, ErrBandwidthPermission
	}
	fresh, err := access.FreshPlatformPermissions(db, ctx, actor)
	if err != nil {
		return nil, errors.Join(ErrBandwidthPermission, err)
	}
	if !fresh.Permissions[access.PermissionHostBandwidthManage] {
		return nil, ErrBandwidthPermission
	}
	global := database.WithDepartmentScope(database.WithoutProjectResourceVisibility(ctx), database.DepartmentScope{
		UserID: actor, DepartmentID: database.DefaultDepartmentID, AllDepartments: true,
	})
	return db.WithContext(global), nil
}

func (s *Service) SaveBandwidth(ctx context.Context, actor, primary string, in BandwidthInput) (*BandwidthView, error) {
	if in.Enabled {
		in.Members = slices.Clone(in.Members)
		in.ExcludeCIDRs = slices.Clone(in.ExcludeCIDRs)
		if err := in.normalize(primary); err != nil {
			return nil, bandwidthError(ctx, primary, "host_bandwidth_validate", err)
		}
	}
	var changed []string
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tx, err := authorizedBandwidthDB(ctx, tx, actor)
		if err != nil {
			return err
		}
		row, data, err := readBandwidth(tx, primary, true)
		if err != nil {
			return err
		}
		if data.isPool() {
			return ErrBandwidthOccupied
		}
		if data.Version != in.Version || (data.State == "removing" && in.Enabled) {
			return ErrBandwidthVersion
		}
		if !in.Enabled {
			if !data.Enabled && data.State != "removing" {
				return ErrBandwidthVersion
			}
			in = data.BandwidthInput
			in.Enabled = false
		}
		ids := in.ids(primary)
		hosts, err := bandwidthTargets(tx, ids, true)
		if err != nil {
			return err
		}
		if row.RowID == 0 {
			row = model.HostBandwidthPolicy{ID: uuid.NewString(), PrimaryID: primary, DepartmentID: database.DefaultDepartmentID}
		}
		if data.Enabled || data.State == "removing" {
			if !in.sameTargets(data.BandwidthInput) {
				return ErrBandwidthTopology
			}
			for i, m := range data.Members {
				in.Members[i].AppliedKbps = m.AppliedKbps
			}
		} else {
			bindings := make([]model.HostBandwidthBinding, 0, len(hosts))
			for _, id := range ids {
				h := hosts[id]
				if !isBuiltinLocalHost(h) && (h.SSHHostKeyFingerprint == "" || h.SSHCredentialCiphertext == "") {
					return ErrBandwidthSSH
				}
				bindings = append(bindings, model.HostBandwidthBinding{HostID: id, PrimaryID: primary, Fingerprint: bandwidthPin(h)})
			}
			var occupied int64
			if err = tx.Model(&model.HostBandwidthBinding{}).Where("host_id IN ?", ids).Count(&occupied).Error; err != nil {
				return err
			}
			if occupied > 0 {
				return ErrBandwidthOccupied
			}
			if err = s.probeBandwidth(ctx, hosts, primary, row.ID, &in, bindings); err != nil {
				return err
			}
			if err = tx.Create(&bindings).Error; err != nil {
				return err
			}
		}
		row.ActorID, row.ContextProject = actor, ""
		row.NextCheck = new(time.Now().UTC())
		in.Version = uuid.NewString()
		if data.Mode != in.Mode || data.State == "disabled" {
			data.PrimaryKbps, data.SampledAt, data.Bytes, data.AppliedKbps = nil, nil, 0, 0
		}
		data.BandwidthInput = in
		data.VerifiedAt = nil
		data.State, data.Message = "pending", "正在应用带宽设置"
		if !in.Enabled {
			data.State, data.Message = "removing", "正在撤销限速规则"
		}
		if err = storeBandwidth(tx, &row, &data); err != nil {
			return err
		}
		changed = ids
		return tx.Exec("SELECT pg_notify('edo_queue', 'host_bandwidth')").Error
	})
	if err != nil {
		return nil, bandwidthError(ctx, primary, "host_bandwidth_save", err)
	}
	for _, id := range changed {
		s.realtime.Changed(ctx, "host_bandwidth", id)
	}
	return s.Bandwidth(ctx, primary)
}

func storeBandwidth(tx *gorm.DB, row *model.HostBandwidthPolicy, data *bandwidthRecord) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	row.Data = string(raw)
	if row.RowID == 0 {
		return tx.Create(row).Error
	}
	return tx.Model(row).Select("data", "actor_id", "context_project", "next_check", "updated_at").Updates(row).Error
}

func (s *Service) bandwidthRemote(ctx context.Context, h model.Host, op bandwidthOperation) (bandwidthResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var result bandwidthResult
	var err error
	switch {
	case s.bandwidthRun != nil:
		result, err = s.bandwidthRun(ctx, h, op)
	case isBuiltinLocalHost(h):
		if _, preview := os.LookupEnv("EDO_HOST_NETWORK_PREVIEW"); preview {
			err = ErrBandwidthReadOnly
		} else {
			result, err = runBandwidthExecutor(ctx, op)
		}
	default:
		result, err = s.runBandwidthSSH(ctx, h, op)
	}
	if err != nil {
		slog.WarnContext(ctx, "执行主机带宽操作失败", "operation", "host_bandwidth_"+op.Action, "host_id", h.ID, "err", err)
	}
	return result, err
}

// 启用前只读核对，任何一台失败均不下发规则。自动识别到的网卡随后固定在策略中。
func (s *Service) probeBandwidth(ctx context.Context, hosts map[string]model.Host, primary, owner string, in *BandwidthInput, bindings []model.HostBandwidthBinding) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make([]error, len(hosts))
	for i, id := range in.ids(primary) {
		wg.Go(func() {
			action, device := "sample", &in.Interface
			if in.Mode == bandwidthFixed {
				action = "probe"
			} else if i > 0 {
				action, device = "probe", &in.Members[i-1].Interface
			}
			result, err := s.bandwidthRemote(ctx, hosts[id], bandwidthOperation{Action: action, Interface: *device, Owner: owner})
			if err != nil || !validBandwidthDevice(result.Interface) {
				errs[i] = errors.Join(ErrBandwidthProbe, err)
				return
			}
			*device = result.Interface
			if result.Identity != "" {
				bindings[i].NetworkIdentity = &result.Identity
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	// 通过不同连接登记的同一出口不能同时占据受保护和限速两种角色。
	seen := make(map[string]bool)
	for _, b := range bindings {
		if b.NetworkIdentity == nil {
			continue
		}
		if seen[*b.NetworkIdentity] {
			return ErrBandwidthTarget
		}
		seen[*b.NetworkIdentity] = true
	}
	return nil
}
