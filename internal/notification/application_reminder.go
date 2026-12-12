package notification

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"time"

	"gorm.io/gorm"

	"edo/internal/model"
)

const reminderSource = "application_expiry"
const notificationCancelled model.NotificationStatus = "cancelled"

func reminderKey(l model.ApplicationLifetime, channelID string) string {
	return fmt.Sprintf("%s:%s:%d:%s", reminderSource, l.ID, l.Version, channelID)
}

// EnqueueApplicationReminder 与到期标记共用调用方事务。返回 pending 表示仍有停用的渠道待重试。
func (s Service) EnqueueApplicationReminder(ctx context.Context, tx *gorm.DB, app model.Application, l model.ApplicationLifetime) (bool, error) {
	s.db = tx
	route := "/applications?" + url.Values{"access": {"1"}, "application": {app.ID}, "project": {app.ProjectID}}.Encode()
	body := fmt.Sprintf("应用“%s”将于 %s 到期，届时将停用应用并回收自动分配的域名。请在 EDO 的“应用 → 关联资源 → 域名与期限”中续期或改为长期。\n%s", app.Name, l.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"), route)
	pending := false
	for _, id := range l.ChannelIDs {
		_, err := s.Enqueue(ctx, EnqueueInput{ChannelID: id, Title: "EDO 应用即将到期", Message: body, Severity: model.NotificationWarning, Source: reminderSource, SourceID: app.ID, DedupeKey: reminderKey(l, id)})
		if errors.Is(err, ErrChannelNotFound) {
			slog.WarnContext(ctx, "应用到期提醒渠道已停用或不可用", "operation", "application_expiry_enqueue", "project_id", app.ProjectID, "application_id", app.ID, "channel_id", id, "err", err)
			pending = true
			continue
		}
		if err != nil {
			return false, err
		}
	}
	return pending, nil
}

// 实际投递前检查申请时的应用、版本和渠道，续期、删除、跨项目转移后不发送旧提醒。
func (s *Service) reminderCurrent(ctx context.Context, item model.Notification) (bool, error) {
	db := s.db.WithContext(ctx)
	var l model.ApplicationLifetime
	app := db.Model(&model.Application{}).Select("1").Where("uuid = ? AND project_id = ? AND department_id = ?", item.SourceID, item.ProjectID, item.DepartmentID)
	err := db.Where("project_id = ? AND department_id = ? AND application_id = ? AND expires_at > ? AND expired_at IS NULL AND EXISTS (?)", item.ProjectID, item.DepartmentID, item.SourceID, time.Now().UTC(), app).Take(&l).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return item.DedupeKey != nil && *item.DedupeKey == reminderKey(l, item.ChannelID) && slices.Contains(l.ChannelIDs, item.ChannelID), nil
}
