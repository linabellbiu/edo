package host

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
)

const (
	poolNone       = "none"
	poolManual     = "manual"
	poolDynamic    = "dynamic"
	maxPoolMembers = 500
)

var (
	ErrBandwidthName        = errors.New("请填写 1 到 64 个字符的带宽名称，同一部门内不能重名")
	ErrBandwidthQuota       = errors.New("请为至少一台主机设置上限，单台上限不能超过总带宽")
	ErrBandwidthPriority    = errors.New("请选择至少一台优先主机和一台参与分配的主机，后者每台至少需要 100 Kbps")
	ErrBandwidthNotEmpty    = errors.New("请先停止限速并解除全部主机关联")
	ErrBandwidthPoolMissing = errors.New("带宽不存在或无权访问")
)

// 带宽本身拥有稳定的 UUID。沿用策略表中的调度键和绑定唯一约束，
// 使新旧策略都不能重复占用同一台主机。旧策略的调度键仍为主机 ID。
func (p BandwidthInput) isPool() bool {
	return p.Mode == poolNone || p.Mode == poolManual || p.Mode == poolDynamic
}

type BandwidthPool struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	Version      string                `json:"version"`
	Mode         string                `json:"mode"`
	TotalMbps    int                   `json:"total_mbps"`
	ExcludeCIDRs []string              `json:"exclude_cidrs"`
	Members      []BandwidthPoolMember `json:"members"`
	State        string                `json:"state"`
	Message      string                `json:"message"`
	Legacy       bool                  `json:"legacy,omitempty"`
	SampledAt    *time.Time            `json:"sampled_at,omitempty"`
}

type BandwidthPoolMember struct {
	BandwidthMember
	Name      string `json:"name"`
	Address   string `json:"address"`
	Transport string `json:"transport"`
}

type BandwidthMembership struct {
	Version string   `json:"version"`
	Action  string   `json:"action"`
	HostIDs []string `json:"host_ids"`
}

func (p *bandwidthRecord) poolView(hosts map[string]model.Host) *BandwidthPool {
	v := &BandwidthPool{SampledAt: p.SampledAt, ID: p.PrimaryID, Name: p.PoolName, Version: p.Version, Mode: p.Mode, TotalMbps: p.TotalMbps, State: p.State, Message: p.Message, ExcludeCIDRs: p.ExcludeCIDRs, Members: []BandwidthPoolMember{}}
	if v.ExcludeCIDRs == nil {
		v.ExcludeCIDRs = []string{}
	}
	appendHost := func(m BandwidthMember) {
		h := hosts[m.HostID]
		if isBuiltinLocalHost(h) {
			h.Address = detectedHostAddress()
		}
		v.Members = append(v.Members, BandwidthPoolMember{BandwidthMember: m, Name: h.Name, Transport: bandwidthTransport(h), Address: h.Address})
	}
	if !p.isPool() {
		v.Name, v.Legacy, v.Mode = hosts[p.PrimaryID].Name, true, poolDynamic
		m := BandwidthMember{HostID: p.PrimaryID, Interface: p.Interface, Priority: true, SampledKbps: p.PrimaryKbps, State: p.State}
		if p.Mode == bandwidthFixed {
			v.Mode = poolManual
			m.Priority = false
			m.MaxMbps = p.TotalMbps
			m.AppliedKbps = p.AppliedKbps
		}
		appendHost(m)
	}
	for _, m := range p.Members {
		appendHost(m)
	}
	return v
}

func bandwidthScope(ctx context.Context, actor string) (database.DepartmentScope, error) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || actor == "" || scope.UserID != actor || (scope.DepartmentID == "" && !scope.AllDepartments) {
		return scope, ErrBandwidthPermission
	}
	if scope.AllDepartments {
		scope.ProjectID = ""
		if scope.DepartmentID == "" {
			scope.DepartmentID = database.DefaultDepartmentID
		}
	}
	return scope, nil
}

func poolScope(db *gorm.DB, scope database.DepartmentScope) *gorm.DB {
	if !scope.AllDepartments {
		db = db.Where("department_id = ? AND (context_project = '' OR context_project = ?)", scope.DepartmentID, scope.ProjectID)
	}
	return db.Where("uuid = primary_id OR next_check IS NOT NULL")
}

// 目录只查可见主机，不连接 SSH，也不为每个成员单独发起查询。
func (s *Service) BandwidthPools(ctx context.Context, actor string) ([]BandwidthPool, error) {
	out, err := s.listBandwidthPools(ctx, actor)
	if err != nil {
		return nil, bandwidthError(ctx, "", "host_bandwidth_pools", err)
	}
	return out, nil
}

func (s *Service) listBandwidthPools(ctx context.Context, actor string) ([]BandwidthPool, error) {
	scope, err := bandwidthScope(ctx, actor)
	if err != nil {
		return nil, err
	}
	db := s.db.WithContext(ctx)
	if err = bandwidthAuthorized(ctx, db, actor, scope.DepartmentID); err != nil {
		return nil, err
	}
	var rows []model.HostBandwidthPolicy
	if err = poolScope(db, scope).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	data := make([]bandwidthRecord, len(rows))
	var ids []string
	for i, row := range rows {
		_, p, err := decodeBandwidth(row, row.PrimaryID)
		if err != nil {
			return nil, err
		}
		if p.Enabled && row.NextCheck != nil && time.Since(*row.NextCheck) > 30*time.Second {
			p.State, p.Message = "degraded", "调度延迟，当前显示上次确认的上限"
		}
		data[i] = p
		ids = append(ids, p.ids(row.PrimaryID)...)
	}
	var items []model.Host
	if len(ids) > 0 {
		if err = bandwidthHosts(db).Select(bandwidthListColumns+", address").Where("uuid IN ?", ids).Find(&items).Error; err != nil {
			return nil, err
		}
	}
	hosts := make(map[string]model.Host, len(items))
	for _, h := range items {
		hosts[h.ID] = h
	}
	out := make([]BandwidthPool, 0, len(rows))
	for i, p := range data {
		if slices.ContainsFunc(p.ids(p.PrimaryID), func(id string) bool { return hosts[id].DepartmentID != rows[i].DepartmentID }) {
			continue
		}
		out = append(out, *p.poolView(hosts))
	}
	return out, nil
}

func checkPoolName(tx *gorm.DB, row model.HostBandwidthPolicy, name string, total int) error {
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return ErrBandwidthName
	}
	if total < 1 || total > 100000 {
		return ErrBandwidthInput
	}
	// 按部门和名称串行化重名检查，不阻塞其他带宽的限速与采样。
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "edo.bandwidth/"+row.DepartmentID+"/"+name).Error; err != nil {
		return err
	}
	var count int64
	if err := tx.Model(&model.HostBandwidthPolicy{}).Where("department_id = ? AND uuid = primary_id AND uuid <> ? AND data->>'pool_name' = ?", row.DepartmentID, row.ID, name).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrBandwidthName
	}
	return nil
}

func (s *Service) CreateBandwidthPool(ctx context.Context, actor, name string, total int) (*BandwidthPool, error) {
	scope, err := bandwidthScope(ctx, actor)
	if err != nil {
		return nil, bandwidthError(ctx, "", "host_bandwidth_create", err)
	}
	id := uuid.NewString()
	row := model.HostBandwidthPolicy{ID: id, PrimaryID: id, DepartmentID: scope.DepartmentID, ActorID: actor, ContextProject: scope.ProjectID}
	p := bandwidthRecord{PoolName: strings.TrimSpace(name)}
	p.PrimaryID, p.Version, p.Mode, p.State, p.TotalMbps = id, uuid.NewString(), poolNone, "disabled", total
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := bandwidthAuthorized(ctx, tx, actor, row.DepartmentID); err != nil {
			return err
		}
		if err := checkPoolName(tx, row, p.PoolName, total); err != nil {
			return err
		}
		return storeBandwidth(tx, &row, &p)
	})
	if err != nil {
		return nil, bandwidthError(ctx, id, "host_bandwidth_create", err)
	}
	s.realtime.Changed(ctx, "host_bandwidth", id)
	return p.poolView(nil), nil
}

type poolMutation struct {
	operation  string
	version    string
	settings   *BandwidthPool
	membership *BandwidthMembership
}

func (s *Service) SaveBandwidthPool(ctx context.Context, actor, id string, in BandwidthPool) (*BandwidthPool, error) {
	return s.mutatePool(ctx, actor, id, poolMutation{operation: "host_bandwidth_quota", version: in.Version, settings: &in})
}

func (s *Service) ChangeBandwidthMembers(ctx context.Context, actor, id string, in BandwidthMembership) (*BandwidthPool, error) {
	return s.mutatePool(ctx, actor, id, poolMutation{operation: "host_bandwidth_associate", version: in.Version, membership: &in})
}

func (s *Service) DeleteBandwidthPool(ctx context.Context, actor, id, version string) error {
	_, err := s.mutatePool(ctx, actor, id, poolMutation{operation: "host_bandwidth_delete", version: version})
	return err
}

func (s *Service) mutatePool(ctx context.Context, actor, id string, change poolMutation) (*BandwidthPool, error) {
	var out *BandwidthPool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scope, err := bandwidthScope(ctx, actor)
		if err != nil {
			return err
		}
		var row model.HostBandwidthPolicy
		if err = poolScope(tx, scope).Clauses(clause.Locking{Strength: "UPDATE"}).Where("primary_id = ?", id).Limit(1).Find(&row).Error; err != nil {
			return err
		}
		if row.RowID == 0 {
			return ErrBandwidthPoolMissing
		}
		if err = bandwidthAuthorized(ctx, tx, actor, row.DepartmentID); err != nil {
			return err
		}
		_, p, err := decodeBandwidth(row, id)
		if err != nil {
			return err
		}
		if change.version == "" || p.Version != change.version {
			return ErrBandwidthVersion
		}
		if !p.isPool() && (change.settings == nil || change.settings.Mode != poolNone) {
			return ErrBandwidthTopology
		}
		if change.membership == nil && change.settings == nil {
			if len(p.Members) > 0 || row.NextCheck != nil {
				return ErrBandwidthNotEmpty
			}
			return tx.Delete(&row).Error
		}
		ids := p.ids(id)
		if in := change.membership; in != nil {
			if row.NextCheck != nil {
				return ErrBandwidthTopology
			}
			if len(in.HostIDs) == 0 || len(in.HostIDs) > maxPoolMembers || (in.Action != "add" && in.Action != "remove") {
				return ErrBandwidthInput
			}
			if in.Action == "add" {
				ids = append(ids, in.HostIDs...)
			}
			if len(ids) > maxPoolMembers {
				return ErrBandwidthInput
			}
		}
		hosts := map[string]model.Host{}
		if len(ids) > 0 {
			hosts, err = bandwidthTargets(tx, ids, true)
			if err != nil {
				return err
			}
			if hosts[ids[0]].DepartmentID != row.DepartmentID {
				return ErrBandwidthTarget
			}
		}
		if change.membership != nil {
			if err = p.changeMembers(tx, hosts, *change.membership); err != nil {
				return err
			}
		} else {
			if err = s.editPool(ctx, tx, &row, &p, hosts, *change.settings); err != nil {
				return err
			}
		}
		p.Version = uuid.NewString()
		row.ActorID = actor
		if row.ContextProject == "" && row.NextCheck != nil {
			row.ContextProject = scope.ProjectID
		}
		if err = storeBandwidth(tx, &row, &p); err != nil {
			return err
		}
		out = p.poolView(hosts)
		if row.NextCheck != nil {
			return tx.Exec("SELECT pg_notify('edo_queue', 'host_bandwidth')").Error
		}
		return nil
	})
	if err != nil {
		return nil, bandwidthError(ctx, id, change.operation, err)
	}
	s.realtime.Changed(ctx, "host_bandwidth", id)
	return out, nil
}

func (p *bandwidthRecord) changeMembers(tx *gorm.DB, hosts map[string]model.Host, in BandwidthMembership) error {
	selected := make(map[string]bool, len(in.HostIDs))
	bindings := make([]model.HostBandwidthBinding, 0, len(in.HostIDs))
	for _, id := range in.HostIDs {
		h, ok := hosts[id]
		if !ok || selected[id] {
			return ErrBandwidthTarget
		}
		selected[id] = true
		if in.Action == "add" {
			bindings = append(bindings, model.HostBandwidthBinding{HostID: id, PrimaryID: p.PrimaryID, Fingerprint: bandwidthPin(h)})
			p.Members = append(p.Members, BandwidthMember{HostID: id, State: "disabled"})
		}
	}
	if in.Action == "add" {
		var count int64
		if err := tx.Model(&model.HostBandwidthBinding{}).Where("host_id IN ?", in.HostIDs).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrBandwidthOccupied
		}
		return tx.Create(&bindings).Error
	}
	result := tx.Where("primary_id = ? AND host_id IN ?", p.PrimaryID, in.HostIDs).Delete(&model.HostBandwidthBinding{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(in.HostIDs)) {
		return ErrBandwidthTarget
	}
	p.Members = slices.DeleteFunc(p.Members, func(m BandwidthMember) bool { return selected[m.HostID] })
	return nil
}
