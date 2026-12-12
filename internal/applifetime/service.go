// Package applifetime 管理应用期限与到期提醒。入口鉴权和域名回收分别由 API 和域名协调器负责。
package applifetime

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/notification"
)

const Permanent = "permanent"

var (
	ErrInvalid  = errors.New("请选择有效的应用期限")
	ErrChannels = errors.New("短期应用需选择 1 至 10 个本项目已启用的通知渠道")
	ErrNotFound = errors.New("应用不存在或不在当前项目中")
	ErrVersion  = errors.New("应用期限已变更，请刷新后再试")
	ErrExpired  = errors.New("应用已到期，请先续期或改为长期")
)

func PublicError(err error) string {
	for _, known := range []error{ErrInvalid, ErrChannels, ErrNotFound, ErrVersion, ErrExpired} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return ""
}

type Input struct {
	Term       string   `json:"term"`
	ChannelIDs []string `json:"channel_ids"`
	Renew      bool     `json:"renew"`
	Version    uint64   `json:"version"`
}

type View struct {
	ApplicationID string     `json:"application_id"`
	Term          string     `json:"term"`
	ChannelIDs    []string   `json:"channel_ids"`
	Version       uint64     `json:"version"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Expired       bool       `json:"expired"`
	RemindedAt    *time.Time `json:"reminded_at,omitempty"`
}

type ChannelOption struct {
	ID   string                        `gorm:"column:uuid" json:"id"`
	Name string                        `json:"name"`
	Type model.NotificationChannelType `json:"type"`
}

type Service struct {
	db            *gorm.DB
	notifications *notification.Service
	now           func() time.Time
}

func NewService(db *gorm.DB, notifications *notification.Service) *Service {
	return &Service{db: db, notifications: notifications, now: time.Now}
}

func view(l model.ApplicationLifetime, now time.Time) View {
	return View{ApplicationID: l.ApplicationID, Term: l.Term, ChannelIDs: append([]string{}, l.ChannelIDs...), Version: l.Version, ExpiresAt: l.ExpiresAt, Expired: l.ExpiresAt != nil && !l.ExpiresAt.After(now), RemindedAt: l.RemindedAt}
}

func logError(ctx context.Context, op, projectID, applicationID string, err error) error {
	if err != nil {
		slog.ErrorContext(ctx, "应用期限操作失败", "operation", op, "project_id", projectID, "application_id", applicationID, "err", err)
	}
	return err
}

func (s *Service) Options(ctx context.Context, projectID string) ([]ChannelOption, error) {
	if projectID == "" {
		return nil, logError(ctx, "lifetime_channels", projectID, "", ErrNotFound)
	}
	options := []ChannelOption{}
	err := s.db.WithContext(ctx).Model(&model.NotificationChannel{}).Select("uuid", "name", "type").Where("project_id = ? AND is_active = ?", projectID, true).Order("name ASC").Find(&options).Error
	return options, logError(ctx, "lifetime_channels", projectID, "", err)
}

// List 只接受调用方已授权的应用 ID，额外核对项目归属和软删除状态。
func (s *Service) List(ctx context.Context, projectID string, applicationIDs []string) (map[string]View, error) {
	result := make(map[string]View, len(applicationIDs))
	if len(applicationIDs) == 0 {
		return result, nil
	}
	if projectID == "" {
		return nil, logError(ctx, "lifetime_list", projectID, "", ErrNotFound)
	}
	db := s.db.WithContext(ctx)
	applicationIDs = slices.Clone(applicationIDs)
	slices.Sort(applicationIDs)
	applicationIDs = slices.Compact(applicationIDs)
	var ids []string
	if err := db.Model(&model.Application{}).Where("project_id = ? AND uuid IN ?", projectID, applicationIDs).Pluck("uuid", &ids).Error; err != nil {
		return nil, logError(ctx, "lifetime_list", projectID, "", err)
	}
	for _, id := range ids {
		result[id] = View{ApplicationID: id, Term: Permanent, ChannelIDs: []string{}}
	}
	if len(ids) == 0 {
		return result, nil
	}
	var records []model.ApplicationLifetime
	if err := db.Where("project_id = ? AND application_id IN ?", projectID, ids).Find(&records).Error; err != nil {
		return nil, logError(ctx, "lifetime_list", projectID, "", err)
	}
	now := s.now()
	for _, record := range records {
		result[record.ApplicationID] = view(record, now)
	}
	return result, nil
}

// 以 UTC 计算，追加自然月时月底夹到下月最后一天，避免 1 月 31 日跨入 3 月。
func deadlines(start time.Time, term string) (*time.Time, *time.Time, error) {
	var expiry time.Time
	lead := 24 * time.Hour
	switch term {
	case Permanent:
		return nil, nil, nil
	case "1d":
		expiry = start.AddDate(0, 0, 1)
		lead = 6 * time.Hour
	case "3d":
		expiry = start.AddDate(0, 0, 3)
	case "7d":
		expiry = start.AddDate(0, 0, 7)
	case "1m":
		first := start.AddDate(0, 1, 1-start.Day())
		last := first.AddDate(0, 1, -1)
		expiry = first.AddDate(0, 0, min(start.Day(), last.Day())-1)
	default:
		return nil, nil, ErrInvalid
	}
	remind := expiry.Add(-lead)
	return &expiry, &remind, nil
}

func lockApplication(tx *gorm.DB, projectID, applicationID string) (model.Application, error) {
	var app model.Application
	// 与应用启停和删除使用同一行写锁。SQLite 在首次读取前取得写锁。
	if tx.Dialector.Name() == "sqlite" {
		if err := tx.Model(&model.Application{}).Where("project_id = ? AND uuid = ?", projectID, applicationID).UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
			return app, err
		}
	}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid", "project_id", "department_id", "name", "is_active").Take(&app, "project_id = ? AND uuid = ?", projectID, applicationID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return app, err
}

func (s *Service) Save(ctx context.Context, projectID, applicationID, actorID string, input Input) (View, error) {
	var result View
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scope, _ := database.DepartmentScopeFromContext(ctx)
		if projectID == "" || applicationID == "" || actorID == "" || (scope.UserID != "" && scope.UserID != actorID) {
			return ErrNotFound
		}
		app, err := lockApplication(tx, projectID, applicationID)
		if err != nil {
			return err
		}
		var entry model.ApplicationLifetime
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&entry, "project_id = ? AND application_id = ?", projectID, applicationID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			entry = model.ApplicationLifetime{ID: uuid.NewString(), ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, ApplicationID: app.ID}
		} else if err != nil {
			return err
		}
		if entry.Version != input.Version {
			return ErrVersion
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		start := now
		if input.Renew {
			if input.Term == Permanent || entry.ExpiresAt == nil {
				return ErrInvalid
			}
			if entry.ExpiresAt.After(now) {
				start = *entry.ExpiresAt
			}
		}
		expiry, remind, err := deadlines(start, input.Term)
		if err != nil {
			return err
		}
		ids := []string{}
		if expiry != nil {
			if len(input.ChannelIDs) == 0 || len(input.ChannelIDs) > 10 {
				return ErrChannels
			}
			for _, id := range input.ChannelIDs {
				if id = strings.TrimSpace(id); id == "" || len(id) > 36 {
					return ErrChannels
				}
				ids = append(ids, id)
			}
			slices.Sort(ids)
			ids = slices.Compact(ids)
			// 保持与项目迁移相同的锁顺序，避免检查后渠道被另一项目接管。
			var found []string
			if err := tx.Model(&model.NotificationChannel{}).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("project_id = ? AND department_id = ? AND is_active = ? AND uuid IN ?", app.ProjectID, app.DepartmentID, true, ids).
				Order("uuid").Pluck("uuid", &found).Error; err != nil {
				return err
			}
			if len(found) != len(ids) {
				return ErrChannels
			}
		}
		// 到期与下一次扫描之间也应先释放原域名。未到期的续期只更新期限。
		if entry.ExpiresAt != nil && !entry.ExpiresAt.After(now) && entry.ExpiredAt == nil {
			if err := expire(ctx, tx, app, &entry, now); err != nil {
				return err
			}
		}
		entry.Term, entry.ChannelIDs, entry.UpdatedBy = input.Term, ids, actorID
		entry.ExpiresAt, entry.RemindAt, entry.RemindedAt, entry.ExpiredAt = expiry, remind, nil, nil
		entry.Version++
		if entry.RowID == 0 {
			if err := tx.Create(&entry).Error; err != nil {
				return err
			}
		} else {
			update := tx.Model(&entry).Where("version = ?", input.Version).Select("term", "channel_ids", "updated_by", "expires_at", "remind_at", "reminded_at", "expired_at", "version", "updated_at").Updates(&entry)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return ErrVersion
			}
		}
		result = view(entry, now)
		return nil
	})
	return result, logError(ctx, "lifetime_save", projectID, applicationID, err)
}

// CheckActive 仅在已锁定并授权的应用上调用。到期后即使后台下一次扫描尚未执行也不可绕过续期。
func CheckActive(tx *gorm.DB, applicationID string) error {
	var l model.ApplicationLifetime
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("expires_at").Take(&l, "application_id = ?", applicationID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err == nil && l.ExpiresAt != nil && !l.ExpiresAt.After(time.Now()) {
		err = ErrExpired
	}
	return logError(tx.Statement.Context, "lifetime_active", "", applicationID, err)
}
