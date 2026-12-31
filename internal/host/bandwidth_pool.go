package host

import (
	"context"
	"errors"
	"log/slog"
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
	ErrBandwidthName         = errors.New("请填写 1 到 64 个字符的带宽名称，名称不能重复")
	ErrBandwidthQuota        = errors.New("请为至少一台主机设置上限，单台上限不能超过总带宽")
	ErrBandwidthPriority     = errors.New("请至少选择一台优先主机和一台普通主机，优先主机不设置限速")
	ErrBandwidthMinimum      = errors.New("最低带宽不能低于 0.1 Mbps，也不能超过单机上限或总带宽")
	ErrBandwidthMinimumTotal = errors.New("普通主机的最低带宽合计不能超过总带宽")
	ErrBandwidthNotEmpty     = errors.New("删除带宽前，请先移除全部关联主机")
	ErrBandwidthRemoving     = errors.New("正在撤销限速，请稍后再调整关联主机")
	ErrBandwidthLastPriority = errors.New("仍有主机参与分配，请至少保留一台优先主机")
	ErrBandwidthPoolMissing  = errors.New("带宽不存在或无权访问")
)

// 带宽本身拥有稳定的 UUID。沿用策略表中的调度键和绑定唯一约束，
// 使新旧策略都不能重复占用同一台主机。旧策略的调度键仍为主机 ID。
func (p BandwidthInput) isPool() bool {
	return p.Mode == poolNone || p.Mode == poolManual || p.Mode == poolDynamic
}

type BandwidthPool struct {
	ID                 string                `json:"id"`
	Name               string                `json:"name"`
	Version            string                `json:"version"`
	Mode               string                `json:"mode"`
	TotalMbps          int                   `json:"total_mbps"`
	ExcludeCIDRs       []string              `json:"exclude_cidrs"`
	Members            []BandwidthPoolMember `json:"members"`
	State              string                `json:"state"`
	Message            string                `json:"message"`
	Legacy             bool                  `json:"legacy,omitempty"`
	HasUnassignedShare bool                  `json:"has_unassigned_share,omitempty"`
	SampledAt          *time.Time            `json:"sampled_at,omitempty"`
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
	v.HasUnassignedShare = p.Unassigned != (bandwidthShare{})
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

func poolScope(db *gorm.DB) *gorm.DB {
	return db.Where("uuid = primary_id OR next_check IS NOT NULL")
}

// 带宽目录批量查询成员，不连接 SSH。
func (s *Service) BandwidthPools(ctx context.Context, actor string) ([]BandwidthPool, error) {
	out, err := s.listBandwidthPools(ctx, actor)
	if err != nil {
		return nil, bandwidthError(ctx, "", "host_bandwidth_pools", err)
	}
	return out, nil
}

func (s *Service) listBandwidthPools(ctx context.Context, actor string) ([]BandwidthPool, error) {
	db, err := authorizedBandwidthDB(ctx, s.db, actor)
	if err != nil {
		return nil, err
	}
	var rows []model.HostBandwidthPolicy
	if err = poolScope(db).Order("id").Find(&rows).Error; err != nil {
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
	for _, p := range data {
		if slices.ContainsFunc(p.ids(p.PrimaryID), func(id string) bool { return hosts[id].ID == "" }) {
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
	// 按全局名称串行化重名检查，不阻塞其他带宽的限速与采样。
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "edo.bandwidth/"+name).Error; err != nil {
		return err
	}
	var count int64
	if err := tx.Model(&model.HostBandwidthPolicy{}).Where("uuid = primary_id AND uuid <> ? AND data->>'pool_name' = ?", row.ID, name).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrBandwidthName
	}
	return nil
}

func (s *Service) CreateBandwidthPool(ctx context.Context, actor, name string, total int) (*BandwidthPool, error) {
	id := uuid.NewString()
	// 保留原表的非空列，带宽的访问范围仅由平台权限决定。
	row := model.HostBandwidthPolicy{ID: id, PrimaryID: id, DepartmentID: database.DefaultDepartmentID, ActorID: actor}
	p := bandwidthRecord{PoolName: strings.TrimSpace(name)}
	p.PrimaryID, p.Version, p.Mode, p.State, p.TotalMbps = id, uuid.NewString(), poolNone, "disabled", total
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tx, err := authorizedBandwidthDB(ctx, tx, actor)
		if err != nil {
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
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	return s.mutatePool(ctx, actor, id, poolMutation{operation: "host_bandwidth_associate", version: in.Version, membership: &in})
}

func (s *Service) DeleteBandwidthPool(ctx context.Context, actor, id, version string) error {
	_, err := s.mutatePool(ctx, actor, id, poolMutation{operation: "host_bandwidth_delete", version: version})
	return err
}

func (s *Service) mutatePool(ctx context.Context, actor, id string, change poolMutation) (*BandwidthPool, error) {
	var out *BandwidthPool
	var revoking bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tx, err := authorizedBandwidthDB(ctx, tx, actor)
		if err != nil {
			return err
		}
		var row model.HostBandwidthPolicy
		if err = poolScope(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("primary_id = ?", id).Limit(1).Find(&row).Error; err != nil {
			return err
		}
		if row.RowID == 0 {
			return ErrBandwidthPoolMissing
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
			if len(in.HostIDs) == 0 || len(in.HostIDs) > maxPoolMembers || (in.Action != "add" && in.Action != "remove") {
				return ErrBandwidthInput
			}
			// 整组撤销期间必须保留原成员和对应的内核规则身份。
			if row.NextCheck != nil && !p.Enabled {
				return ErrBandwidthRemoving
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
		}
		var revoke []BandwidthMember
		if in := change.membership; in == nil {
			err = s.editPool(ctx, tx, &row, &p, hosts, *change.settings)
		} else if in.Action == "add" {
			err = s.addPoolMembers(ctx, tx, row, &p, hosts, in.HostIDs)
		} else {
			revoke, err = p.removePoolMembers(tx, &row, hosts, in.HostIDs)
		}
		if err != nil {
			return err
		}
		// 沿用原调度时间和优先主机计数，避免短时间重复采样导致整组临时降速。
		if change.membership != nil && change.membership.Action == "add" && p.Mode == poolDynamic && p.State == "active" {
			p.State, p.Message = "pending", "将在下次采样时分配带宽"
		}
		p.Version = uuid.NewString()
		row.ActorID, row.ContextProject = actor, ""
		if err = storeBandwidth(tx, &row, &p); err != nil {
			return err
		}
		out = p.poolView(hosts)
		if row.NextCheck != nil {
			if err = tx.Exec("SELECT pg_notify('edo_queue', 'host_bandwidth')").Error; err != nil {
				return err
			}
		}
		// 先完成全部数据库校验和写入，再在持锁期间撤销所选规则，全部成功方可提交。
		if len(revoke) > 0 {
			revoking = true
			return errors.Join(s.updateRemovedLimits(ctx, id, hosts, revoke, p.ExcludeCIDRs, "remove")...)
		}
		return nil
	})
	if err != nil {
		if revoking {
			if restoreErr := s.restorePoolLimits(ctx, actor, id, change.version, change.membership.HostIDs); restoreErr != nil {
				slog.ErrorContext(ctx, "恢复原主机限速失败，将由调度器复核", "operation", "host_bandwidth_restore", "pool_id", id, "err", restoreErr)
			}
		}
		return nil, bandwidthError(ctx, id, change.operation, err)
	}
	s.realtime.Changed(ctx, "host_bandwidth", id)
	return out, nil
}

func (s *Service) addPoolMembers(ctx context.Context, tx *gorm.DB, row model.HostBandwidthPolicy, p *bandwidthRecord, hosts map[string]model.Host, ids []string) error {
	previous := *p
	bindings := make([]model.HostBandwidthBinding, 0, len(ids))
	for _, id := range ids {
		h, ok := hosts[id]
		if !ok {
			return ErrBandwidthTarget
		}
		bindings = append(bindings, model.HostBandwidthBinding{HostID: id, PrimaryID: p.PrimaryID, Fingerprint: bandwidthPin(h)})
		// 手动模式默认不限速，动态模式默认作为普通主机参与余量分配。
		m := BandwidthMember{HostID: id, State: "disabled"}
		if p.Mode == poolDynamic {
			m.State = "pending"
		}
		p.Members = append(p.Members, m)
	}
	if err := p.checkPoolQuota(); err != nil {
		return err
	}
	var count int64
	if err := tx.Model(&model.HostBandwidthBinding{}).Where("host_id IN ?", ids).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrBandwidthOccupied
	}
	if err := tx.Create(&bindings).Error; err != nil {
		return err
	}
	if p.Enabled {
		p.Unassigned = bandwidthShare{}
		return s.probePool(ctx, tx, row, hosts, &previous, &p.BandwidthInput)
	}
	return nil
}

func (p *bandwidthRecord) dynamicCap(m BandwidthMember) int {
	if m.MaxMbps == 0 {
		return p.TotalMbps
	}
	return m.MaxMbps
}

func (p *bandwidthRecord) retainShare(m BandwidthMember) {
	if m.Priority {
		if m.SampledKbps != nil {
			p.Unassigned.FixedKbps = min(p.Unassigned.FixedKbps+min(*m.SampledKbps, p.TotalMbps*1000), p.TotalMbps*1000)
		}
		return
	}
	// 刚添加便移除、尚未参与分配的主机没有份额。
	if m.State == "pending" && m.AppliedKbps == 0 {
		return
	}
	p.Unassigned.FixedKbps += m.minimumKbps()
	p.Unassigned.WeightKbps += int64(p.dynamicCap(m)*1000 - m.minimumKbps())
}

func (p *bandwidthRecord) removePoolMembers(tx *gorm.DB, row *model.HostBandwidthPolicy, hosts map[string]model.Host, ids []string) ([]BandwidthMember, error) {
	if p.Enabled {
		if _, err := poolPins(tx, row.ID, hosts); err != nil {
			return nil, err
		}
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if _, ok := hosts[id]; !ok || selected[id] {
			return nil, ErrBandwidthTarget
		}
		selected[id] = true
	}
	result := tx.Where("primary_id = ? AND host_id IN ?", p.PrimaryID, ids).Delete(&model.HostBandwidthBinding{})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != int64(len(ids)) {
		return nil, ErrBandwidthTarget
	}
	var revoke []BandwidthMember
	p.Members = slices.DeleteFunc(p.Members, func(m BandwidthMember) bool {
		if !selected[m.HostID] {
			return false
		}
		if p.Enabled && !m.Priority && m.State != "disabled" {
			revoke = append(revoke, m)
		}
		if p.Enabled && p.Mode == poolDynamic {
			p.retainShare(m)
		}
		delete(p.Counters, m.HostID)
		return true
	})
	if !p.Enabled {
		return nil, nil
	}
	// 删除优先主机时，总发送字节也只保留其余优先主机上轮的计数。
	if p.Mode == poolDynamic {
		p.Bytes = 0
		for _, n := range p.Counters {
			p.Bytes += n
		}
		if slices.ContainsFunc(p.Members, func(m BandwidthMember) bool { return !m.Priority }) {
			if !slices.ContainsFunc(p.Members, func(m BandwidthMember) bool { return m.Priority }) {
				return nil, ErrBandwidthLastPriority
			}
			return revoke, nil
		}
	} else if slices.ContainsFunc(p.Members, func(m BandwidthMember) bool { return m.MaxMbps > 0 }) {
		return revoke, nil
	} else if slices.ContainsFunc(p.Members, func(m BandwidthMember) bool { return m.State != "disabled" }) {
		// 其余主机已设为零上限，但原规则尚未清除。继续交给调度器完成撤销。
		p.Enabled, p.State, p.Message = false, "removing", "正在撤销限速，主机关联将保留"
		row.NextCheck = new(time.Now().UTC())
		return revoke, nil
	}
	row.NextCheck = nil
	return revoke, p.finishPoolRemoval(tx)
}

func (s *Service) updateRemovedLimits(ctx context.Context, owner string, hosts map[string]model.Host, members []BandwidthMember, cidrs []string, action string) []error {
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	errs := make([]error, len(members))
	forPoolMembers(len(members), func(i int) {
		m := members[i]
		op := bandwidthOperation{Action: action, Owner: owner, Interface: m.Interface, ExcludeCIDRs: cidrs}
		if action == "apply" {
			op.Kbps = m.AppliedKbps
		}
		_, errs[i] = s.bandwidthRemote(ctx, hosts[m.HostID], op)
	})
	return errs
}

// 数据库回滚不会恢复远端规则。重新持锁确认版本、授权及主机身份，再恢复本批可能已被撤销的上限。
func (s *Service) restorePoolLimits(ctx context.Context, actor, id, version string, ids []string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	retry := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tx, err := authorizedBandwidthDB(ctx, tx, actor)
		if err != nil {
			return err
		}
		row, p, err := readBandwidth(tx, id, true)
		if err != nil || row.ID != id || p.Version != version || !p.Enabled {
			return err
		}
		hosts, err := bandwidthTargets(tx, p.ids(id), true)
		if err != nil {
			return err
		}
		if _, err = poolPins(tx, id, hosts); err != nil {
			return err
		}
		var restore []BandwidthMember
		for _, m := range p.Members {
			if !m.Priority && m.AppliedKbps > 0 && (p.Mode == poolDynamic || m.MaxMbps > 0) && slices.Contains(ids, m.HostID) {
				restore = append(restore, m)
			}
		}
		// 为记录未恢复的主机预留事务时间，避免调度器把它们当成已生效而跳过。
		runCtx, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		failed := make(map[string]bool)
		for i, err := range s.updateRemovedLimits(runCtx, id, hosts, restore, p.ExcludeCIDRs, "apply") {
			if err != nil {
				failed[restore[i].HostID] = true
			}
		}
		if len(failed) == 0 {
			return nil
		}
		for i := range p.Members {
			m := &p.Members[i]
			if failed[m.HostID] {
				m.State, m.Message = "degraded", "原限速尚未恢复，将自动重试"
			}
		}
		p.State, p.Message = "degraded", "部分主机限速尚未恢复，将自动重试"
		if p.Mode == poolManual || row.NextCheck == nil {
			row.NextCheck = new(time.Now().UTC())
		}
		if err := storeBandwidth(tx, &row, &p); err != nil {
			return err
		}
		retry = true
		return tx.Exec("SELECT pg_notify('edo_queue', 'host_bandwidth')").Error
	})
	if err == nil && retry {
		s.realtime.Changed(ctx, "host_bandwidth", id)
	}
	return err
}
