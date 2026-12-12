package applifetime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/notification"
	"edo/internal/secret"
	"edo/internal/testutil"
)

type noHTTP struct{ t *testing.T }

func (h noHTTP) Do(*http.Request) (*http.Response, error) {
	h.t.Fatal("失效的提醒触发了外部投递")
	return nil, errors.New("测试禁止外部投递")
}

type fixture struct {
	*Service
	app            model.Application
	ctx            context.Context
	actor, channel string
	clock          time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	db := testutil.NewDatabase(t)
	secrets, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	n := notification.NewService(db, secrets, noHTTP{t}, 3)
	f := &fixture{Service: NewService(db, n), actor: uuid.NewString(), clock: time.Now().UTC().Truncate(time.Second)}
	f.now = func() time.Time { return f.clock }
	f.ctx = database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.actor, ProjectID: database.GlobalDefaultProjectID(), DepartmentID: database.DefaultDepartmentID})
	f.app = model.Application{ID: uuid.NewString(), Name: "demo", RepositoryID: uuid.NewString(), IsActive: true}
	if err := db.WithContext(f.ctx).Create(&model.GitRepository{ID: f.app.RepositoryID, Name: "demo", CreatedBy: f.actor}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.WithContext(f.ctx).Create(&f.app).Error; err != nil {
		t.Fatal(err)
	}
	f.channel = f.newChannel(t, f.ctx, "提醒渠道")
	return f
}

func (f *fixture) newChannel(t *testing.T, ctx context.Context, name string) string {
	t.Helper()
	endpoint := "https://notify.example.com/hooks/secret"
	channel, err := f.notifications.CreateChannel(ctx, f.actor, notification.ChannelInput{Name: name, Type: "feishu", Endpoint: &endpoint})
	if err != nil {
		t.Fatal(err)
	}
	return channel.ID
}

func (f *fixture) save(t *testing.T, input Input) View {
	t.Helper()
	v, err := f.Save(f.ctx, f.app.ProjectID, f.app.ID, f.actor, input)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *fixture) sweep(t *testing.T) {
	t.Helper()
	if err := f.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) list(t *testing.T) View {
	t.Helper()
	views, err := f.List(f.ctx, f.app.ProjectID, []string{f.app.ID, f.app.ID, uuid.NewString()})
	if err != nil || len(views) != 1 || views[f.app.ID].ApplicationID != f.app.ID {
		t.Fatalf("批量查询异常: %+v %v", views, err)
	}
	return views[f.app.ID]
}

func TestTermCalendar(t *testing.T) {
	start := time.Date(2024, 1, 31, 12, 13, 14, 0, time.UTC)
	for _, tc := range []struct {
		term            string
		days, leadHours int
	}{
		{"1d", 1, 6}, {"3d", 3, 24}, {"7d", 7, 24}, {"1m", 29, 24},
	} {
		expiry, remind, err := deadlines(start, tc.term)
		if err != nil || !expiry.Equal(start.AddDate(0, 0, tc.days)) || expiry.Sub(*remind) != time.Duration(tc.leadHours)*time.Hour {
			t.Fatalf("期限 %s 的截止时间或提醒时间不正确: %v %v %v", tc.term, expiry, remind, err)
		}
	}
}

func TestDefaultsScopeAndRevision(t *testing.T) {
	f := setup(t)
	if v := f.list(t); v.Term != Permanent || v.ExpiresAt != nil || v.Expired || v.Version != 0 || v.ChannelIDs == nil {
		t.Fatalf("默认期限不正确: %+v", v)
	}
	if err := CheckActive(f.db.WithContext(f.ctx), f.app.ID); err != nil {
		t.Fatal(err)
	}
	foreign := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.actor, ProjectID: uuid.NewString(), DepartmentID: database.DefaultDepartmentID})
	other := f.newChannel(t, foreign, "其他项目")
	disabled := f.newChannel(t, f.ctx, "停用渠道")
	if err := f.notifications.SetChannelActive(f.ctx, disabled, false); err != nil {
		t.Fatal(err)
	}
	opts, err := f.Options(f.ctx, f.app.ProjectID)
	if err != nil || len(opts) != 1 || opts[0].ID != f.channel || opts[0].Type != "feishu" {
		t.Fatalf("候选范围错误: %+v %v", opts, err)
	}
	raw, err := json.Marshal(opts)
	if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "endpoint") || strings.Contains(string(raw), "token") {
		t.Fatalf("候选项泄露凭据: %s %v", raw, err)
	}
	if views, err := f.List(foreign, f.app.ProjectID, []string{f.app.ID}); err != nil || len(views) != 0 {
		t.Fatalf("跨项目读取: %+v %v", views, err)
	}
	if _, err := f.Save(foreign, f.app.ProjectID, f.app.ID, f.actor, Input{Term: Permanent}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("跨项目变更未被阻止: %v", err)
	}
	for _, tc := range []struct {
		input Input
		want  error
	}{
		{Input{Term: "2d"}, ErrInvalid}, {Input{Term: "1d", Renew: true}, ErrInvalid},
		{Input{Term: "1d"}, ErrChannels}, {Input{Term: "1d", ChannelIDs: []string{other}}, ErrChannels},
		{Input{Term: "1d", ChannelIDs: []string{disabled}}, ErrChannels},
		{Input{Term: "1d", ChannelIDs: make([]string, 11)}, ErrChannels},
		{Input{Term: Permanent, Version: 1}, ErrVersion},
	} {
		if _, err := f.Save(f.ctx, f.app.ProjectID, f.app.ID, f.actor, tc.input); !errors.Is(err, tc.want) || PublicError(err) == "" {
			t.Fatalf("无效期限应返回 %v，实际 %v", tc.want, err)
		}
	}
	if PublicError(errors.New("数据库错误")) != "" {
		t.Fatal("对外暴露内部错误")
	}
	v := f.save(t, Input{Term: "3d", ChannelIDs: []string{f.channel, f.channel}})
	if v.Version != 1 || v.Expired || !slices.Equal(v.ChannelIDs, []string{f.channel}) || !v.ExpiresAt.Equal(f.clock.AddDate(0, 0, 3)) {
		t.Fatalf("创建期限错误: %+v", v)
	}
	if _, err := f.Save(f.ctx, f.app.ProjectID, f.app.ID, f.actor, Input{Term: Permanent, Version: 0}); !errors.Is(err, ErrVersion) {
		t.Fatalf("过期版本可覆盖新值: %v", err)
	}
	f.clock = f.clock.Add(time.Hour)
	v = f.save(t, Input{Term: "7d", ChannelIDs: v.ChannelIDs, Version: v.Version, Renew: true})
	if !v.ExpiresAt.Equal(f.clock.AddDate(0, 0, 10).Add(-time.Hour)) || v.Version != 2 {
		t.Fatalf("续期错误: %+v", v)
	}
	f.save(t, Input{Term: Permanent, Version: v.Version, ChannelIDs: v.ChannelIDs})
	if v = f.list(t); v.ExpiresAt != nil || v.Expired || v.RemindedAt != nil || len(v.ChannelIDs) != 0 || v.Term != Permanent || v.Version != 3 {
		t.Fatalf("改为长期仍有定时任务: %+v", v)
	}
}

func TestRemindersDedupeRecoverAndSuppressStaleJobs(t *testing.T) {
	f := setup(t)
	second := f.newChannel(t, f.ctx, "第二个渠道")
	v := f.save(t, Input{Term: "1d", ChannelIDs: []string{f.channel, second}})
	if err := f.notifications.SetChannelActive(f.ctx, second, false); err != nil {
		t.Fatal(err)
	}
	f.clock = v.ExpiresAt.Add(-6*time.Hour - time.Second)
	f.sweep(t)
	read := func(want int) []model.Notification {
		t.Helper()
		items, err := f.notifications.List(f.ctx, 100)
		if err != nil || len(items) != want {
			t.Fatalf("应有 %d 个提醒，实际 %+v %v", want, items, err)
		}
		return items
	}
	read(0)
	f.clock = f.clock.Add(time.Second)
	f.sweep(t)
	item := read(1)[0]
	if item.JobID == "" || item.SourceID != f.app.ID || item.ChannelID != f.channel || !strings.Contains(item.Message, "application="+f.app.ID) || !strings.Contains(item.Message, "project="+f.app.ProjectID) || f.list(t).RemindedAt != nil {
		t.Fatalf("提醒内容或部分入队状态错误: %+v", item)
	}
	if err := f.notifications.SetChannelActive(f.ctx, second, true); err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(10 * time.Minute)
	f.sweep(t)
	f.sweep(t)
	items := read(2)
	if f.list(t).RemindedAt == nil || items[0].ChannelID == items[1].ChannelID {
		t.Fatal("停用渠道恢复后未分别入队")
	}
	var candidate model.ApplicationLifetime
	if err := f.db.Take(&candidate, "application_id = ?", f.app.ID).Error; err != nil {
		t.Fatal(err)
	}
	f.save(t, Input{Term: "3d", Renew: true, Version: v.Version, ChannelIDs: v.ChannelIDs})
	f.clock = *v.ExpiresAt
	if err := f.process(t.Context(), candidate); err != nil {
		t.Fatal(err)
	}
	var app model.Application
	if err := f.db.Take(&app, "uuid = ?", f.app.ID).Error; err != nil || !app.IsActive || f.list(t).RemindedAt != nil {
		t.Fatalf("过期候选误停已续期的应用: %+v %v", app, err)
	}
	for _, n := range items {
		if err := f.notifications.Dispatch(f.ctx, n.ID, n.JobID); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range read(2) {
		if n.Status != "cancelled" || n.SentAt != nil {
			t.Fatalf("旧版本提醒未取消: %+v", n)
		}
	}
}

func TestExpireOnlyOnceAndAllowRenewal(t *testing.T) {
	f := setup(t)
	f.clock = f.clock.Add(-48 * time.Hour)
	v := f.save(t, Input{Term: "1d", ChannelIDs: []string{f.channel}})
	if err := CheckActive(f.db.WithContext(f.ctx), f.app.ID); !errors.Is(err, ErrExpired) {
		t.Fatalf("扫描前可绕过到期限制: %v", err)
	}
	f.clock = f.clock.Add(48 * time.Hour)
	f.sweep(t)
	f.sweep(t)
	if !f.list(t).Expired {
		t.Fatal("未标记到期")
	}
	var count int64
	if err := f.db.Model(&model.AuditLog{}).Where("resource_id = ? AND action = ?", f.app.ID, "application.expire").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("到期审计异常 %d %v", count, err)
	}
	if items, err := f.notifications.List(f.ctx, 10); err != nil || len(items) > 0 {
		t.Fatalf("过期后补发提醒: %v %v", items, err)
	}
	v = f.save(t, Input{Term: "1d", Version: v.Version, Renew: true, ChannelIDs: v.ChannelIDs})
	if v.Expired || !v.ExpiresAt.Equal(f.clock.Add(24*time.Hour)) {
		t.Fatalf("过期后续期时间错误: %+v", v)
	}
	if err := CheckActive(f.db.WithContext(f.ctx), f.app.ID); err != nil {
		t.Fatal(err)
	}
	var app model.Application
	if err := f.db.Take(&app, "uuid = ?", f.app.ID).Error; err != nil || app.IsActive {
		t.Fatalf("到期应停用并保留应用，续期后需手动启用: %+v %v", app, err)
	}
}

func TestDeletedApplicationNeverReminded(t *testing.T) {
	f := setup(t)
	v := f.save(t, Input{Term: "1d", ChannelIDs: []string{f.channel}})
	if err := f.db.Delete(&f.app).Error; err != nil {
		t.Fatal(err)
	}
	f.clock = v.ExpiresAt.Add(-time.Hour)
	f.sweep(t)
	if items, err := f.notifications.List(f.ctx, 10); err != nil || len(items) > 0 {
		t.Fatalf("删除后仍有提醒: %v %v", items, err)
	}
	if views, err := f.List(f.ctx, f.app.ProjectID, []string{f.app.ID}); err != nil || len(views) != 0 {
		t.Fatalf("已删除应用仍可查: %+v %v", views, err)
	}
}

func TestExpiryMarksDomainForReleaseBeforeLateRenewal(t *testing.T) {
	for _, tc := range []struct {
		name       string
		sweepFirst bool
	}{{"定时扫描", true}, {"扫描前续期", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			v := f.save(t, Input{Term: "1d", ChannelIDs: []string{f.channel}})
			until := v.ExpiresAt.Add(time.Hour)
			binding := model.ApplicationDomain{ID: uuid.NewString(), ApplicationID: f.app.ID, DomainID: uuid.NewString(), Name: "demo.example.com", Status: "active", NextAttempt: until, Claim: uuid.NewString(), ClaimUntil: &until}
			if err := f.db.WithContext(f.ctx).Create(&binding).Error; err != nil {
				t.Fatal(err)
			}
			f.clock = *v.ExpiresAt
			if tc.sweepFirst {
				f.sweep(t)
			}
			v = f.save(t, Input{Term: "3d", Version: v.Version, ChannelIDs: v.ChannelIDs, Renew: true})
			var current model.ApplicationDomain
			if err := f.db.Take(&current, "uuid = ?", binding.ID).Error; err != nil || current.Status != "releasing" || current.Message != "正在释放域名" || !current.NextAttempt.Equal(f.clock) || current.Claim != binding.Claim || current.ClaimUntil == nil || !current.ClaimUntil.Equal(until) {
				t.Fatalf("未原子登记释放或丢失租约: %+v %v", current, err)
			}
			var app model.Application
			if err := f.db.Take(&app, "uuid = ?", f.app.ID).Error; err != nil || app.IsActive || v.Expired || f.list(t).Expired {
				t.Fatalf("到期后续期不应自动启用应用，且应允许手动启用: %+v %+v %v", app, v, err)
			}
			f.clock = *v.ExpiresAt
			f.sweep(t)
			var count int64
			if err := f.db.Model(&model.AuditLog{}).Where("resource_id = ? AND action = ?", f.app.ID, "application.expire").Count(&count).Error; err != nil || count != 2 {
				t.Fatalf("续期后无法再次到期 %d %v", count, err)
			}
		})
	}
}

type fakeBot struct{ calls int }

func (b *fakeBot) Do(*http.Request) (*http.Response, error) {
	b.calls++
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":0}`))}, nil
}

func TestDispatchCurrentReminderOnly(t *testing.T) {
	f := setup(t)
	v := f.save(t, Input{Term: "1d", ChannelIDs: []string{f.channel}})
	f.clock = v.ExpiresAt.Add(-4 * time.Hour)
	f.sweep(t)
	items, err := f.notifications.List(f.ctx, 100)
	if err != nil || len(items) != 1 {
		t.Fatalf("提醒任务数量错误 %d %v", len(items), err)
	}
	bot := &fakeBot{}
	secrets, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	worker := notification.NewService(f.db, secrets, bot, 3)
	for range 2 {
		if err := worker.Dispatch(f.ctx, items[0].ID, items[0].JobID); err != nil {
			t.Fatal(err)
		}
	}
	if bot.calls != 1 {
		t.Fatalf("有效提醒发送了 %d 次", bot.calls)
	}
	v = f.save(t, Input{Term: "1d", Version: v.Version, Renew: true, ChannelIDs: v.ChannelIDs})
	f.clock = v.ExpiresAt.Add(-4 * time.Hour)
	f.sweep(t)
	items, err = f.notifications.List(f.ctx, 100)
	if err != nil || len(items) != 2 {
		t.Fatalf("续期后未生成新提醒 %d %v", len(items), err)
	}
	if err := f.db.Delete(&f.app).Error; err != nil {
		t.Fatal(err)
	}
	if err := worker.Dispatch(f.ctx, items[0].ID, items[0].JobID); err != nil || bot.calls != 1 {
		t.Fatalf("应用已删除仍发送提醒 %d %v", bot.calls, err)
	}
}

func TestOnlyOneConcurrentRenewalCanCommit(t *testing.T) {
	f := setup(t)
	second := NewService(testutil.ReopenDatabase(t, f.db), nil)
	second.now = f.now
	v := f.save(t, Input{Term: "1d", ChannelIDs: []string{f.channel}})
	input := Input{Term: "3d", Renew: true, Version: v.Version, ChannelIDs: v.ChannelIDs}
	var wg sync.WaitGroup
	start := make(chan struct{})
	var errs [2]error
	for i, svc := range []*Service{f.Service, second} {
		wg.Go(func() {
			<-start
			_, errs[i] = svc.Save(f.ctx, f.app.ProjectID, f.app.ID, f.actor, input)
		})
	}
	close(start)
	wg.Wait()
	if !(errors.Is(errs[0], ErrVersion) && errs[1] == nil || errors.Is(errs[1], ErrVersion) && errs[0] == nil) {
		t.Fatalf("并发续期只允许一次生效: %v", errs)
	}
	if result := f.list(t); result.Version != 2 || !result.ExpiresAt.Equal(v.ExpiresAt.Add(72*time.Hour)) {
		t.Fatalf("重复续期: %+v", result)
	}
}
