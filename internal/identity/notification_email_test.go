package identity

import (
	"context"
	"errors"
	"testing"

	"edo/internal/model"
)

func TestNotificationMailerUsesCurrentProviderAndDomainRestrictions(t *testing.T) {
	s, db, closeTest := newIdentityTestService(t)
	defer closeTest()
	ctx := t.Context()
	addr := "demo@example.com"
	m := NewNotificationMailer(db, s.secrets)
	sent := 0
	m.send = func(_ context.Context, settings EmailSettings, address, title, body string) error {
		if settings.Password == nil || *settings.Password != "smtp-test-password" || address != addr || title != "应用提醒" || body != "即将到期" {
			t.Fatal("错误的发件配置、收件地址或消息")
		}
		sent++
		return nil
	}
	if err := m.Validate(ctx, addr); !errors.Is(err, ErrEmailUnavailable) {
		t.Fatalf("缺少发件配置却通过: %v", err)
	}
	provider, err := s.Create(ctx, emailTestInput(), identityTestAdmin(t, s).ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(ctx, "demo@other.example.com"); !errors.Is(err, ErrEmailUnavailable) {
		t.Fatalf("允许了未授权的收件域名: %v", err)
	}
	if err := m.Validate(ctx, "bad\r\naddress@example.com"); !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("无效地址未被拒绝: %v", err)
	}
	if err := m.Validate(ctx, addr); err != nil {
		t.Fatal(err)
	}
	if err := m.Send(ctx, addr, "应用提醒\n抄送", "即将到期"); err == nil {
		t.Fatal("带换行符的标题不应发送")
	}
	if err := m.Send(ctx, addr, "应用提醒", "即将到期"); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.IdentityProvider{}).Where("uuid = ?", provider.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := m.Send(ctx, addr, "应用提醒", "即将到期"); !errors.Is(err, ErrEmailUnavailable) || sent != 1 {
		t.Fatalf("停用后发件或重复投递: %d %v", sent, err)
	}
}
