package applifetime

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/model"
)

// Sweep 只做持久化变更，网络发送交给已有通知任务。到期处理优先于提醒，单个应用失败不阻塞其他应用。
func (s *Service) Sweep(ctx context.Context) error {
	cutoff := s.now().UTC()
	var firstErr error
	for _, expire := range []bool{true, false} {
		const size = 100
		var cursor uint64
		for {
			var rows []model.ApplicationLifetime
			db := s.db.WithContext(ctx)
			// 不重复扫描已删除应用。读候选只保留锁定所需的标识，实际到期时间在应用锁内复核。
			live := db.Model(&model.Application{}).Select("1").Where("applications.uuid = application_lifetimes.application_id AND applications.project_id = application_lifetimes.project_id AND applications.department_id = application_lifetimes.department_id")
			q := db.Select("id", "application_id", "department_id", "project_id").Where("id > ? AND expired_at IS NULL AND EXISTS (?)", cursor, live)
			if expire {
				q = q.Where("expires_at <= ?", cutoff)
			} else {
				q = q.Where("expires_at > ? AND remind_at <= ? AND reminded_at IS NULL", cutoff, cutoff)
			}
			if err := q.Order("id").Limit(size).Find(&rows).Error; err != nil {
				return logError(ctx, "lifetime_scan", "", "", err)
			}
			for _, row := range rows {
				cursor = row.RowID
				if err := ctx.Err(); err != nil {
					return logError(ctx, "lifetime_scan", row.ProjectID, row.ApplicationID, err)
				}
				if err := s.process(ctx, row); err != nil {
					logError(ctx, "lifetime_process", row.ProjectID, row.ApplicationID, err)
					if firstErr == nil {
						firstErr = err
					}
				}
			}
			if len(rows) < size {
				break
			}
		}
	}
	return firstErr
}

func (s *Service) process(ctx context.Context, row model.ApplicationLifetime) error {
	ctx, cancel := context.WithTimeout(database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: row.ProjectID, DepartmentID: row.DepartmentID}), 8*time.Second)
	defer cancel()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		app, err := lockApplication(tx, row.ProjectID, row.ApplicationID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var current model.ApplicationLifetime
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current, "id = ? AND application_id = ?", row.RowID, app.ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.ExpiresAt == nil || current.ExpiredAt != nil {
			return nil
		}
		now := s.now().UTC()
		if !current.ExpiresAt.After(now) {
			return expire(ctx, tx, app, &current, now)
		}
		if current.RemindAt == nil || current.RemindAt.After(now) || current.RemindedAt != nil {
			return nil
		}
		if s.notifications == nil {
			return errors.New("应用到期提醒服务不可用")
		}
		pending, err := s.notifications.EnqueueApplicationReminder(ctx, tx, app, current)
		if err != nil {
			return err
		}
		if pending {
			// 已入队的渠道由版本和渠道 ID 去重；本轮停用的渠道可在到期前恢复。
			return tx.Model(&current).Update("remind_at", now.Add(10*time.Minute)).Error
		}
		return tx.Model(&current).Update("reminded_at", now).Error
	})
}

// MarkDomainReleasing 在已锁定原应用的事务内登记回收意图，保留正在执行的任务租约。
func MarkDomainReleasing(tx *gorm.DB, applicationID string, now time.Time) error {
	return tx.Model(&model.ApplicationDomain{}).Where("application_id = ?", applicationID).
		Updates(map[string]any{"status": "releasing", "message": "正在释放域名", "next_attempt": now}).Error
}

func expire(ctx context.Context, tx *gorm.DB, app model.Application, current *model.ApplicationLifetime, now time.Time) error {
	if app.IsActive {
		if err := tx.Model(&model.Application{}).Where("uuid = ?", app.ID).Updates(map[string]any{"is_active": false, "updated_at": now}).Error; err != nil {
			return err
		}
	}
	if err := MarkDomainReleasing(tx, app.ID, now); err != nil {
		return err
	}
	if err := tx.Model(current).Update("expired_at", now).Error; err != nil {
		return err
	}
	return audit.NewService(tx).Record(ctx, audit.RecordInput{Action: "application.expire", ResourceType: "application", ResourceID: app.ID, Result: model.AuditSucceeded, Metadata: map[string]any{"term": current.Term, "expires_at": current.ExpiresAt, "was_active": app.IsActive}})
}
