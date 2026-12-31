package host

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"edo/internal/model"
)

func (s *Service) editPool(ctx context.Context, tx *gorm.DB, row *model.HostBandwidthPolicy, p *bandwidthRecord, hosts map[string]model.Host, in BandwidthPool) error {
	if in.Mode == poolNone && row.NextCheck != nil {
		// 停用必须使用已落库的网卡和目标。成员、速率等请求字段不得影响撤销范围。
		p.Enabled = false
		p.State, p.Message = "removing", "正在撤销限速，主机关联将保留"
		if !p.isPool() {
			p.Message = "正在撤销旧策略"
		}
		row.NextCheck = new(time.Now().UTC())
		return nil
	}
	if p.State == "removing" || p.Enabled && in.Mode != p.Mode {
		return ErrBandwidthTopology
	}
	name := strings.TrimSpace(in.Name)
	if err := checkPoolName(tx, *row, name, in.TotalMbps); err != nil {
		return err
	}
	next, err := p.poolSettings(in)
	if err != nil {
		return err
	}
	if next.Enabled {
		if err = s.probePool(ctx, tx, *row, hosts, p, &next); err != nil {
			return err
		}
		if p.Enabled && p.Mode == poolDynamic && p.TotalMbps == next.TotalMbps &&
			slices.EqualFunc(p.Members, next.Members, func(a, b BandwidthMember) bool {
				return a.MaxMbps == b.MaxMbps && a.minimumKbps() == b.minimumKbps()
			}) {
			// 沿用原有成员顺序，网卡和优先角色已校验。改名或重试不重分移出的份额。
			if p.State != "degraded" {
				p.PoolName = name
				return nil
			}
		} else {
			p.Unassigned = bandwidthShare{}
		}
		row.NextCheck = new(time.Now().UTC())
		p.State, p.Message = "pending", "正在应用限速"
		if !p.Enabled || next.Mode != poolManual {
			p.VerifiedAt = nil
		}
	}
	p.PoolName, p.BandwidthInput = name, next
	return nil
}

func (p *bandwidthRecord) poolSettings(in BandwidthPool) (BandwidthInput, error) {
	next := BandwidthInput{Mode: in.Mode, Enabled: in.Mode != poolNone, TotalMbps: in.TotalMbps, ExcludeCIDRs: slices.Clone(in.ExcludeCIDRs)}
	if !next.isPool() || len(in.Members) != len(p.Members) || len(in.Members) > maxPoolMembers {
		return next, ErrBandwidthInput
	}
	if err := next.normalizeBypass(); err != nil {
		return next, err
	}
	if p.Enabled && !slices.Equal(next.ExcludeCIDRs, p.ExcludeCIDRs) {
		return next, ErrBandwidthTopology
	}
	requested := make(map[string]BandwidthMember, len(in.Members))
	for _, item := range in.Members {
		requested[item.HostID] = item.BandwidthMember
	}
	for _, old := range p.Members {
		m, ok := requested[old.HostID]
		if !ok {
			return next, ErrBandwidthTarget
		}
		if m.Interface != "" && !validBandwidthDevice(m.Interface) {
			return next, ErrBandwidthInput
		}
		if m.MaxMbps < 0 || m.MaxMbps > next.TotalMbps {
			return next, ErrBandwidthQuota
		}
		if m.Priority && (in.Mode != poolDynamic || m.MaxMbps != 0 || m.MinKbps != 0) {
			return next, ErrBandwidthPriority
		}
		// 停用或旧客户端未提交最低带宽时，保留已保存的设置。
		if in.Mode != poolDynamic || !m.Priority && m.MinKbps == 0 {
			m.MinKbps = old.MinKbps
		}
		if p.Enabled && (old.Interface != m.Interface || old.Priority != m.Priority) {
			return next, ErrBandwidthTopology
		}
		// 只从旧快照继承内核确认值，客户端不能自行声明限速已下发。
		m.SampledKbps = old.SampledKbps
		m.AppliedKbps, m.State, m.Message = old.AppliedKbps, "disabled", ""
		switch {
		case p.Enabled && in.Mode == poolManual && old.MaxMbps == m.MaxMbps:
			// 单独调整上限时，其余主机沿用上次确认的状态，交给例行核验。
			m.State, m.Message = old.State, old.Message
		case in.Mode == poolDynamic || in.Mode == poolManual && m.MaxMbps > 0:
			m.State = "pending"
		case p.Enabled && (old.MaxMbps > 0 || old.State != "disabled"):
			m.State = "removing"
		}
		next.Members = append(next.Members, m)
	}
	return next, next.checkPoolQuota()
}

func (p *BandwidthInput) checkPoolQuota() error {
	if p.Mode == poolManual && !slices.ContainsFunc(p.Members, func(m BandwidthMember) bool { return m.MaxMbps > 0 }) {
		return ErrBandwidthQuota
	}
	if p.Mode == poolDynamic {
		limited, remaining := 0, p.TotalMbps*1000
		for _, m := range p.Members {
			if m.Priority {
				continue
			}
			limited++
			minimum := m.minimumKbps()
			if minimum < bandwidthMinKbps || minimum > p.TotalMbps*1000 || m.MaxMbps > 0 && minimum > m.MaxMbps*1000 {
				return ErrBandwidthMinimum
			}
			if minimum > remaining {
				return ErrBandwidthMinimumTotal
			}
			remaining -= minimum
		}
		if limited == len(p.Members) || limited == 0 {
			return ErrBandwidthPriority
		}
	}
	return nil
}

// 限制同时发起的 SSH 连接数。每个任务只写入自己对应的结果槽。
func forPoolMembers(n int, run func(int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 12)
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() { defer func() { <-slots }(); run(i) })
	}
	wg.Wait()
}

func poolPins(tx *gorm.DB, id string, hosts map[string]model.Host) (map[string]string, error) {
	var bindings []model.HostBandwidthBinding
	if err := tx.Where("primary_id = ?", id).Find(&bindings).Error; err != nil {
		return nil, err
	}
	if len(bindings) != len(hosts) {
		return nil, ErrBandwidthTarget
	}
	pins := make(map[string]string, len(bindings))
	for _, b := range bindings {
		if h, ok := hosts[b.HostID]; !ok || bandwidthPin(h) != b.Fingerprint {
			return nil, ErrBandwidthTarget
		}
		if b.NetworkIdentity != nil {
			pins[b.HostID] = *b.NetworkIdentity
		}
	}
	return pins, nil
}

func (s *Service) probePool(ctx context.Context, tx *gorm.DB, row model.HostBandwidthPolicy, hosts map[string]model.Host, old *bandwidthRecord, next *BandwidthInput) error {
	pins, err := poolPins(tx, row.ID, hosts)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	results := make([]bandwidthResult, len(next.Members))
	errs := make([]error, len(next.Members))
	forPoolMembers(len(next.Members), func(i int) {
		m := &next.Members[i]
		if next.Mode == poolManual && m.MaxMbps == 0 {
			return
		}
		// 修改配额沿用原成员顺序，新增主机追加到末尾，必须逐一核验其出口网卡。
		if old.Enabled && i < len(old.Members) && (next.Mode == poolDynamic || old.Members[i].MaxMbps != 0) {
			return
		}
		action := "probe"
		if m.Priority {
			action = "sample"
		}
		result, err := s.bandwidthRemote(ctx, hosts[m.HostID], bandwidthOperation{Action: action, Owner: row.ID, Interface: m.Interface})
		if err != nil || !validBandwidthDevice(result.Interface) || m.Interface != "" && result.Interface != m.Interface {
			errs[i] = errors.Join(ErrBandwidthProbe, err)
			return
		}
		results[i], m.Interface = result, result.Interface
	})
	if err := errors.Join(errs...); err != nil {
		return err
	}
	seen := map[string]bool{}
	var changed []model.HostBandwidthBinding
	for i, m := range next.Members {
		identity := pins[m.HostID]
		if result := results[i]; result.Identity != "" && result.Identity != identity {
			identity = result.Identity
			changed = append(changed, model.HostBandwidthBinding{HostID: m.HostID, NetworkIdentity: &identity})
		}
		if identity != "" {
			if seen[identity] {
				return ErrBandwidthTarget
			}
			seen[identity] = true
		}
	}
	for _, b := range changed {
		if err := tx.Model(&model.HostBandwidthBinding{}).Where("host_id = ? AND primary_id = ?", b.HostID, row.ID).Update("network_identity", b.NetworkIdentity).Error; err != nil {
			return err
		}
	}
	return nil
}

func (p *bandwidthRecord) finishPoolRemoval(tx *gorm.DB) error {
	p.Mode, p.Enabled, p.State, p.Message = poolNone, false, "disabled", ""
	p.Unassigned = bandwidthShare{}
	p.Counters, p.PrimaryKbps, p.SampledAt, p.VerifiedAt, p.Bytes = nil, nil, nil, nil, 0
	for i := range p.Members {
		m := &p.Members[i]
		m.SampledKbps = nil
		m.Priority, m.State, m.Message, m.AppliedKbps = false, "disabled", "", 0
	}
	return tx.Model(&model.HostBandwidthBinding{}).Where("primary_id = ?", p.PrimaryID).Update("network_identity", nil).Error
}

func (s *Service) adjustPool(ctx context.Context, hosts map[string]model.Host, owner string, p *bandwidthRecord) {
	p.State, p.Message = "active", ""
	rates := make([]int, len(p.Members))
	if p.Mode == poolDynamic && p.Enabled {
		s.samplePriorities(ctx, hosts, p)
		// 从同一份总量中扣除所有优先主机的实测用量，余量按上限分摊。
		budget := bandwidthRecord{Unassigned: p.Unassigned}
		budget.TotalMbps, budget.PrimaryKbps = p.TotalMbps, p.PrimaryKbps
		var indices []int
		for i, m := range p.Members {
			if m.Priority {
				continue
			}
			m.MaxMbps = p.dynamicCap(m)
			budget.Members = append(budget.Members, m)
			indices = append(indices, i)
		}
		for j, rate := range budget.limits() {
			rates[indices[j]] = rate
		}
	} else if p.Enabled {
		for i, m := range p.Members {
			rates[i] = m.MaxMbps * 1000
		}
	}
	s.applyBandwidthMembers(ctx, hosts, owner, p, rates)
}

// 任一优先主机缺失、重启或计数器回绕时，不得误判成整组空闲。
func (s *Service) samplePriorities(ctx context.Context, hosts map[string]model.Host, p *bandwidthRecord) {
	samples := make([]uint64, len(p.Members))
	forPoolMembers(len(p.Members), func(i int) {
		m := &p.Members[i]
		if !m.Priority {
			return
		}
		m.SampledKbps = nil
		sample, err := s.bandwidthRemote(ctx, hosts[m.HostID], bandwidthOperation{Action: "sample", Interface: m.Interface})
		if err != nil || sample.Interface != m.Interface {
			m.State, m.Message = "degraded", "读取发送速率失败"
			return
		}
		m.State, m.Message = "active", ""
		samples[i] = sample.Bytes
	})
	counters := map[string]uint64{}
	var total uint64
	for i, m := range p.Members {
		if !m.Priority {
			continue
		}
		if m.State != "active" {
			p.SampledAt, p.PrimaryKbps, p.Counters = nil, nil, nil
			p.State, p.Message = "degraded", "优先主机采样失败，其他主机暂用最低速率"
			return
		}
		if prev, ok := p.Counters[m.HostID]; !ok || prev > samples[i] {
			p.SampledAt = nil
		}
		counters[m.HostID] = samples[i]
		total += samples[i]
	}
	now := time.Now().UTC()
	if p.SampledAt != nil {
		for i, m := range p.Members {
			if m.Priority {
				p.Members[i].SampledKbps = sampledRate(now.Sub(*p.SampledAt), p.Counters[m.HostID], samples[i])
			}
		}
	}
	p.Counters = counters
	p.sample(now, total)
	if p.PrimaryKbps == nil {
		p.State, p.Message = "pending", "正在采集优先主机的发送速率，其他主机暂用最低速率"
	}
}
