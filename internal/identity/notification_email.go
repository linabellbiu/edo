package identity

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"gorm.io/gorm"

	"edo/internal/logredact"
	"edo/internal/model"
	"edo/internal/secret"
)

// NotificationMailer 只复用已启用的发件配置和收件域限制，不产生登录验证码或登录会话。
type NotificationMailer struct {
	settings *Service
	send     func(context.Context, EmailSettings, string, string, string) error
}

func NewNotificationMailer(db *gorm.DB, secrets *secret.Manager) *NotificationMailer {
	return &NotificationMailer{settings: &Service{db: db, secrets: secrets}, send: sendTextEmail}
}

func (m *NotificationMailer) lookup(ctx context.Context, address string) (EmailSettings, error) {
	var providers []model.IdentityProvider
	err := m.settings.db.WithContext(ctx).Select("uuid", "client_secret_ciphertext").Where("type = ? AND is_active = ?", TypeEmail, true).Order("id ASC").Find(&providers).Error
	if err != nil {
		slog.ErrorContext(ctx, "读取通知发件配置失败", "operation", "notification_email_lookup", "err", err)
		return EmailSettings{}, ErrEmailUnavailable
	}
	for i := range providers {
		cfg, err := m.settings.emailSettings(&providers[i])
		if err != nil {
			slog.ErrorContext(ctx, "解密通知发件配置失败", "operation", "notification_email_settings", "provider_id", providers[i].ID, "err", err)
			continue
		}
		if emailDomainAllowed(cfg, address) {
			return cfg, nil
		}
	}
	slog.WarnContext(ctx, "没有可用的通知发件配置", "operation", "notification_email_settings", "err", ErrEmailUnavailable)
	return EmailSettings{}, ErrEmailUnavailable
}

func (m *NotificationMailer) Validate(ctx context.Context, address string) error {
	address, err := normalizeEmailAddress(address)
	if err != nil {
		return err
	}
	_, err = m.lookup(ctx, address)
	return err
}

func (m *NotificationMailer) Send(ctx context.Context, address, title, body string) error {
	address, err := normalizeEmailAddress(address)
	if err != nil {
		return err
	}
	cfg, err := m.lookup(ctx, address)
	if err != nil {
		return err
	}
	if strings.ContainsAny(title, "\r\n") {
		return errors.New("通知邮件标题无效")
	}
	if err = m.send(ctx, cfg, address, title, body); err != nil {
		// SMTP 错误可能含有收件地址、服务端响应或认证上下文。
		password := ""
		if cfg.Password != nil {
			password = *cfg.Password
		}
		slog.ErrorContext(ctx, "通知邮件发送失败", "operation", "notification_email_send", "err", logredact.Text(err.Error(), address, cfg.Username, password, cfg.From, title, body))
		return ErrEmailUnavailable
	}
	return nil
}
