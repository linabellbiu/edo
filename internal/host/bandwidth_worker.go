package host

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
)

const bandwidthInterval = 5 * time.Second

func protectBandwidthHost(tx *gorm.DB, id string) error {
	var count int64
	if err := tx.Model(&model.HostBandwidthBinding{}).Where("host_id = ?", id).Count(&count).Error; err != nil {
		slog.ErrorContext(tx.Statement.Context, "查询主机限速关联失败", "operation", "host_bandwidth_guard", "host_id", id, "err", err)
		return err
	}
	if count != 0 {
		slog.WarnContext(tx.Statement.Context, "主机仍参与带宽策略", "operation", "host_bandwidth_guard", "host_id", id, "err", ErrBandwidthOccupied)
		return errors.Join(ErrBandwidthOccupied, ErrHostReferenced)
	}
	return nil
}

// 首次采样、间隔过长或计数器回绕均不能推断空闲。使用实际采样间隔，向上取整。
func (p *bandwidthRecord) sample(now time.Time, bytes uint64) {
	p.PrimaryKbps = nil
	if p.SampledAt != nil {
		p.PrimaryKbps = sampledRate(now.Sub(*p.SampledAt), p.Bytes, bytes)
	}
	p.Bytes, p.SampledAt = bytes, &now
}

func sampledRate(elapsed time.Duration, previous, current uint64) *int {
	if current < previous || elapsed < time.Second || elapsed > 6*bandwidthInterval {
		return nil
	}
	delta := min(current-previous, uint64(1<<45))
	millis := uint64(elapsed.Milliseconds())
	return new(int((delta*8 + millis - 1) / millis))
}

// 所有副机共享同一个预算。先留下各自的最小可用速率，其余按距上限的空间分配。
// 增量向下取整，宁可留下几 Kbps，也不因多台机器分别取整超出预算。
func (p *bandwidthRecord) limits() []int {
	rates := make([]int, len(p.Members))
	floor := len(rates) * bandwidthMinKbps
	available, capacity := 0, 0
	if p.PrimaryKbps != nil {
		available = max(0, (p.TotalMbps-p.MarginMbps)*1000-max(p.ReserveMbps*1000, *p.PrimaryKbps)-floor)
	}
	for _, m := range p.Members {
		capacity += m.MaxMbps*1000 - bandwidthMinKbps
	}
	for i, m := range p.Members {
		room := m.MaxMbps*1000 - bandwidthMinKbps
		rates[i] = bandwidthMinKbps + int(int64(room)*int64(min(available, capacity))/int64(capacity))
	}
	return rates
}

func (s *Service) RunBandwidth(ctx context.Context, queue database.QueueSignal) error {
	queue.Run(ctx, func() (time.Time, error) {
		next, err := s.bandwidthStep(ctx)
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "主机带宽调度失败", "operation", "host_bandwidth_schedule", "err", err)
		}
		return next, err
	})
	return nil
}

// 仅有活动策略时按截止时间唤醒。行锁串行化同一策略的保存、调速与撤销，多个控制面跳过已领取的任务。
func (s *Service) bandwidthStep(ctx context.Context) (time.Time, error) {
	var rows []model.HostBandwidthPolicy
	if err := s.db.WithContext(ctx).Select("primary_id", "next_check").Where("next_check IS NOT NULL").Order("next_check,id").Limit(3).Find(&rows).Error; err != nil {
		return time.Time{}, err
	}
	if len(rows) == 0 {
		return time.Time{}, nil
	}
	var wg sync.WaitGroup
	errs := make([]error, len(rows))
	for i, row := range rows {
		if row.NextCheck.After(time.Now()) {
			break
		}
		wg.Go(func() { errs[i] = s.reconcileBandwidth(ctx, row.PrimaryID) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return time.Time{}, err
	}
	var next model.HostBandwidthPolicy
	err := s.db.WithContext(ctx).Select("next_check").Where("next_check IS NOT NULL").Order("next_check,id").Limit(1).Find(&next).Error
	if err != nil || next.NextCheck == nil {
		return time.Time{}, err
	}
	if time.Until(*next.NextCheck) < 250*time.Millisecond {
		return time.Now().Add(250 * time.Millisecond), nil
	}
	return *next.NextCheck, nil
}

func (s *Service) reconcileBandwidth(ctx context.Context, primary string) error {
	var changed []string
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		start := time.Now().UTC()
		var row model.HostBandwidthPolicy
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("primary_id = ? AND next_check IS NOT NULL AND (uuid = primary_id OR department_id = (SELECT department_id FROM hosts WHERE uuid = ?))", primary, primary).Limit(1).Find(&row).Error; err != nil || row.RowID == 0 {
			return err
		}
		_, data, err := decodeBandwidth(row, primary)
		if err != nil || row.NextCheck == nil || row.NextCheck.After(start) {
			return err
		}
		ids := data.ids(primary)
		if row.ID == "" || (data.isPool() && (len(ids) < 1 || len(ids) > maxPoolMembers || data.Mode == poolNone)) || (data.Mode == bandwidthFixed && len(ids) != 1) || (data.Mode == bandwidthShared && (len(ids) < 2 || len(ids) > 17)) {
			return ErrBandwidthInput
		}
		targets, err := s.authorizeBandwidth(tx, row, ids)
		if err != nil {
			slog.WarnContext(ctx, "主机限速执行范围校验失败", "operation", "host_bandwidth_authorize", "host_id", primary, "err", err)
			data.Message = "授权或主机身份已变化，暂停调度，请管理员核对后重新保存"
			if errors.Is(err, errBandwidthLegacy) {
				data.Message = errBandwidthLegacy.Error()
			}
			if data.Enabled {
				data.State = "degraded"
			}
			row.NextCheck = new(start.Add(30 * time.Second))
		} else {
			runCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
			defer cancel()
			s.adjustBandwidth(runCtx, targets, row.ID, &data)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if data.State == "disabled" {
				if data.isPool() {
					// 停止限速只撤销内核规则，保留用户分配的主机。
					data.finishPoolRemoval()
					if err := tx.Model(&model.HostBandwidthBinding{}).Where("primary_id = ?", primary).Update("network_identity", nil).Error; err != nil {
						return err
					}
				} else if err := tx.Where("primary_id = ?", primary).Delete(&model.HostBandwidthBinding{}).Error; err != nil {
					return err
				}
				row.NextCheck = nil
			} else {
				due := start.Add(bandwidthInterval)
				if (data.Mode == bandwidthFixed || data.Mode == poolManual) && data.State == "active" {
					// 固定速率不需要根据流量重新分配，只定期复核内核规则。
					due = start.Add(30 * time.Second)
				}
				if time.Until(due) < time.Second {
					due = time.Now().UTC().Add(time.Second)
				}
				row.NextCheck = &due
			}
		}
		if err = storeBandwidth(tx, &row, &data); err != nil {
			return err
		}
		changed = ids
		if data.isPool() {
			changed = []string{primary}
		}
		return nil
	})
	if err == nil {
		for _, id := range changed {
			s.realtime.Changed(ctx, "host_bandwidth", id)
		}
	}
	return err
}

func (s *Service) authorizeBandwidth(tx *gorm.DB, row model.HostBandwidthPolicy, ids []string) (map[string]model.Host, error) {
	ctx := tx.Statement.Context
	if err := bandwidthAuthorized(ctx, tx, row.ActorID, row.DepartmentID); err != nil {
		return nil, err
	}
	scoped := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: row.ActorID, DepartmentID: row.DepartmentID})
	if row.ContextProject != "" {
		scoped = database.WithProjectResourceVisibility(scoped, database.ProjectResourceVisibility{ProjectID: row.ContextProject, Kind: "host", Table: "hosts"})
	}
	targets, err := bandwidthTargets(tx.WithContext(scoped), ids, false)
	if err != nil {
		return nil, err
	}
	var bindings []model.HostBandwidthBinding
	if err := tx.Where("primary_id = ?", row.PrimaryID).Find(&bindings).Error; err != nil {
		return nil, err
	}
	if len(bindings) != len(ids) {
		return nil, ErrBandwidthTarget
	}
	for _, b := range bindings {
		h, ok := targets[b.HostID]
		if isBuiltinLocalHost(h) && b.Fingerprint != bandwidthPin(h) {
			return nil, errBandwidthLegacy
		}
		if !ok || h.DepartmentID != row.DepartmentID || bandwidthPin(h) == "" || bandwidthPin(h) != b.Fingerprint {
			return nil, ErrBandwidthTarget
		}
	}
	return targets, nil
}

func bandwidthProblem(err error) string {
	switch {
	case errors.Is(err, errBandwidthConflict):
		return ErrBandwidthExisting.Error()
	case errors.Is(err, errBandwidthPrerequisite):
		return ErrBandwidthTools.Error()
	case errors.Is(err, ErrBandwidthSSH):
		return ErrBandwidthSSH.Error()
	case errors.Is(err, ErrBandwidthExecutor):
		return ErrBandwidthExecutor.Error()
	case errors.Is(err, ErrBandwidthReadOnly):
		return ErrBandwidthReadOnly.Error()
	default:
		return "操作失败，将自动重试"
	}
}

func (s *Service) adjustBandwidth(ctx context.Context, hosts map[string]model.Host, owner string, p *bandwidthRecord) {
	if p.isPool() {
		s.adjustPool(ctx, hosts, owner, p)
		return
	}
	if p.Mode == bandwidthFixed {
		op := bandwidthOperation{Action: "apply", Interface: p.Interface, Owner: owner, Kbps: p.TotalMbps * 1000, ExcludeCIDRs: p.ExcludeCIDRs}
		if !p.Enabled {
			op.Action = "remove"
		}
		_, err := s.bandwidthRemote(ctx, hosts[p.PrimaryID], op)
		switch {
		case err != nil && !p.Enabled:
			p.State, p.Message = "removing", "限速规则尚未撤销，将自动重试"
		case err != nil:
			p.State, p.Message = "degraded", bandwidthProblem(err)
		case p.Enabled:
			p.State, p.Message, p.AppliedKbps = "active", "", op.Kbps
		default:
			p.State, p.Message, p.AppliedKbps = "disabled", "", 0
		}
		return
	}
	p.State, p.Message = "active", ""
	if p.Enabled {
		sample, err := s.bandwidthRemote(ctx, hosts[p.PrimaryID], bandwidthOperation{Action: "sample", Interface: p.Interface})
		if err != nil || sample.Interface != p.Interface {
			p.SampledAt, p.PrimaryKbps = nil, nil
			p.State, p.Message = "degraded", "主机采样失败，尝试将每台限速主机收紧至最低速率"
		} else {
			p.sample(time.Now().UTC(), sample.Bytes)
			if p.PrimaryKbps == nil {
				p.State, p.Message = "pending", "正在采集主机发送速率，暂用最低速率"
			}
		}
	}
	s.applyBandwidthMembers(ctx, hosts, owner, p, p.limits())
}

func (s *Service) applyBandwidthMembers(ctx context.Context, hosts map[string]model.Host, owner string, p *bandwidthRecord, rates []int) {
	verify := p.VerifiedAt == nil || time.Since(*p.VerifiedAt) >= 30*time.Second
	// 先完成降速和状态核对，有副机无法确认时不再放宽其他机器。
	failed := false
	for _, increase := range []bool{false, true} {
		var wg sync.WaitGroup
		slots := make(chan struct{}, 12)
		for i := range p.Members {
			m := &p.Members[i]
			if m.Priority || (p.Mode == poolManual && m.MaxMbps == 0 && m.State == "disabled") {
				continue
			}
			if !p.Enabled {
				if increase || m.State == "disabled" {
					continue
				}
			} else {
				if (m.AppliedKbps != 0 && rates[i] > m.AppliedKbps) != increase {
					continue
				}
				if failed {
					m.Message = "等待其他主机恢复后再提高上限"
					continue
				}
				if !verify && m.State == "active" && m.AppliedKbps == rates[i] {
					continue
				}
			}
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				op := bandwidthOperation{Action: "apply", Owner: owner, Interface: m.Interface, Kbps: rates[i], ExcludeCIDRs: p.ExcludeCIDRs}
				if !p.Enabled || rates[i] == 0 {
					op.Action = "remove"
				}
				_, err := s.bandwidthRemote(ctx, hosts[m.HostID], op)
				switch {
				case err != nil:
					m.State, m.Message = "degraded", bandwidthProblem(err)
				case !p.Enabled || rates[i] == 0:
					m.State, m.Message, m.AppliedKbps = "disabled", "", 0
				default:
					m.State, m.Message, m.AppliedKbps = "active", "", rates[i]
				}
			})
		}
		wg.Wait()
		for i, m := range p.Members {
			if !m.Priority && m.State == "degraded" && (increase || !p.Enabled || m.AppliedKbps == 0 || rates[i] <= m.AppliedKbps) {
				failed = true
			}
		}
	}
	if !p.Enabled {
		if failed {
			p.State, p.Message = "removing", "部分规则尚未撤销，将自动重试"
			return
		}
		p.State, p.Message = "disabled", ""
		p.PrimaryKbps, p.SampledAt, p.VerifiedAt, p.Bytes = nil, nil, nil, 0
	} else if failed {
		p.State, p.Message = "degraded", "部分限速未确认，请检查对应主机状态"
	} else if verify {
		p.VerifiedAt = new(time.Now().UTC())
	}
}
