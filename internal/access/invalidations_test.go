package access

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"edo/internal/auth"
	"edo/internal/cache"
	"edo/internal/config"
	"edo/internal/model"
)

func accessInvalidationSubscription(t *testing.T, service *Service, userID string) *redis.PubSub {
	t.Helper()
	server := miniredis.RunT(t)
	client, err := cache.Open(context.Background(), config.Redis{URL: "redis://" + server.Addr() + "/0", KeyPrefix: "edo:", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	bus := auth.NewInvalidations(client, nil)
	service.SetInvalidations(bus)
	sub, err := bus.Subscribe(context.Background(), userID, "synthetic-session")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	return sub
}

func accessInvalidationBus(t *testing.T, service *Service, userIDs ...string) map[string]*redis.PubSub {
	t.Helper()
	server := miniredis.RunT(t)
	client, err := cache.Open(context.Background(), config.Redis{URL: "redis://" + server.Addr() + "/0", KeyPrefix: "edo:", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	bus := auth.NewInvalidations(client, nil)
	service.SetInvalidations(bus)
	result := make(map[string]*redis.PubSub, len(userIDs))
	for _, userID := range userIDs {
		sub, err := bus.Subscribe(context.Background(), userID, "synthetic-session-"+userID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sub.Close() })
		result[userID] = sub
	}
	return result
}

// accessExpectScopedInvalidation 断言通知只发给目标身份自己的策略频道。
func accessExpectScopedInvalidation(t *testing.T, sub *redis.PubSub, userID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	message, err := sub.ReceiveMessage(ctx)
	if err != nil || message.Payload != "stale" || !strings.Contains(message.Channel, ":policy:"+userID) {
		t.Fatalf("缺少只针对目标身份的失效信号: %v %+v", err, message)
	}
}

func accessExpectNoInvalidation(t *testing.T, sub *redis.PubSub, reason string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if message, err := sub.ReceiveMessage(ctx); err == nil {
		t.Fatalf("%s；无关身份收到失效信号: %+v", reason, message)
	}
}

func accessExpectInvalidation(t *testing.T, sub *redis.PubSub, kind string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	message, err := sub.ReceiveMessage(ctx)
	if err != nil || message.Payload != "stale" || !strings.Contains(message.Channel, ":"+kind+":") {
		t.Fatalf("权限变更缺少失效信号: %v", err)
	}
}

func TestAccessPolicyAndSafeDisableNotifyAfterCommit(t *testing.T) {
	f := newCurrentPermissionFixture(t)
	sub := accessInvalidationSubscription(t, f.service, f.user.ID)
	if err := f.service.SetUserPermissions(context.Background(), f.user.ID, UserPermissionOverrides{Deny: []string{PermissionAuditRead}}); err != nil {
		t.Fatal(err)
	}
	accessExpectInvalidation(t, sub, "policy")
	f.service.watcher = failingRoleWatcher{}
	if err := f.service.SetUserPermissions(context.Background(), f.user.ID, UserPermissionOverrides{Deny: []string{PermissionRoleRead}}); !errors.Is(err, ErrUserAccessSyncDisabled) {
		t.Fatalf("未进入安全停用分支: %v", err)
	}
	accessExpectInvalidation(t, sub, "policy")
	accessExpectInvalidation(t, sub, "user")
	var stored model.User
	if err := f.db.First(&stored, "uuid = ?", f.user.ID).Error; err != nil || stored.IsActive {
		t.Fatal("通知不能替代真实账户停用")
	}
}

// 保存角色权限只影响持有该角色的用户，其他在线页面不应整页重载。
func TestRolePermissionChangeOnlyNotifiesRoleMembers(t *testing.T) {
	f := newCurrentPermissionFixture(t)
	subs := accessInvalidationBus(t, f.service, f.user.ID, "outsider-user")
	if _, err := f.service.UpdateRolePermissions(context.Background(), f.platformRole, []string{PermissionAuditRead}); err != nil {
		t.Fatal(err)
	}
	accessExpectScopedInvalidation(t, subs[f.user.ID], f.user.ID)
	accessExpectNoInvalidation(t, subs["outsider-user"], "保存角色权限后")
	// 没有成员的角色，权限调整不影响任何在线身份。
	empty, err := f.service.CreateRole(context.Background(), RoleInput{Name: "empty-role", DisplayName: "空角色", Permissions: []string{PermissionAuditRead}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.UpdateRolePermissions(context.Background(), empty.ID, []string{PermissionAuditRead, PermissionRoleRead}); err != nil {
		t.Fatal(err)
	}
	accessExpectNoInvalidation(t, subs[f.user.ID], "调整无成员角色")
	accessExpectNoInvalidation(t, subs["outsider-user"], "调整无成员角色")
}

func TestProjectStatusAndDeletionNotify(t *testing.T) {
	f := newCurrentPermissionFixture(t)
	admin := *f.user
	admin.IsSuperuser = true
	if err := f.db.Model(&model.User{}).Where("uuid = ?", admin.ID).Update("is_superuser", true).Error; err != nil {
		t.Fatal(err)
	}
	sub := accessInvalidationSubscription(t, f.service, admin.ID)
	for _, active := range []bool{false, true} {
		if err := f.service.UpdateProject(context.Background(), &admin, f.project.ID, f.project.Name, "", active); err != nil {
			t.Fatal(err)
		}
		accessExpectInvalidation(t, sub, "policy")
	}
	if err := f.service.DeleteProject(context.Background(), &admin, f.project.ID); err != nil {
		t.Fatal(err)
	}
	accessExpectInvalidation(t, sub, "policy")
}
