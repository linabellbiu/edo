package access

import (
	"context"
	"slices"
	"testing"

	"edo/internal/account"
)

func TestHostBandwidthPermissionCatalog(t *testing.T) {
	const code = PermissionHostBandwidthManage
	if code != "host_bandwidth.manage" || !IsKnown(code) || ProjectPermission(code) {
		t.Fatal("带宽管理必须是独立的平台权限")
	}
	entries := Catalog()
	index := slices.IndexFunc(entries, func(item Permission) bool { return item.Code == code })
	if index < 0 {
		t.Fatal("角色权限目录缺少带宽管理")
	}
	p := entries[index]
	if p.Scope != "platform" || p.Group != "基础设施" || p.ResourceName != "带宽管理" || !p.Dangerous {
		t.Fatalf("带宽管理的分组或风险级别不正确: %+v", p)
	}
	for legacy, grants := range LegacyPermissionExpansions {
		if slices.Contains(grants, code) {
			t.Fatalf("旧权限不得自动获得带宽管理: %s", legacy)
		}
	}
}

func TestHostBandwidthExplicitPlatformGrant(t *testing.T) {
	f := newCurrentPermissionFixture(t)
	ctx := t.Context()
	const code = PermissionHostBandwidthManage
	check := func(want bool) {
		t.Helper()
		for _, scope := range []context.Context{ctx, f.ctx} {
			allowed, err := f.service.HasPermission(scope, f.user, code)
			if err != nil || allowed != want {
				t.Fatalf("带宽授权不符合预期: allowed=%t want=%t err=%v", allowed, want, err)
			}
			current, err := f.service.CurrentUserPermissions(scope, f.user)
			if err != nil || slices.Contains(current, code) != want {
				t.Fatalf("当前身份没有反映带宽授权: want=%t err=%v", want, err)
			}
			fresh, err := FreshPlatformPermissions(f.db, scope, f.user.ID)
			if err != nil || fresh.Permissions[code] != want {
				t.Fatalf("实时平台权限未反映带宽授权: want=%t err=%v", want, err)
			}
		}
	}
	setRole := func(grants ...string) {
		t.Helper()
		if _, err := f.service.UpdateRolePermissions(ctx, f.platformRole, grants); err != nil {
			t.Fatal(err)
		}
	}
	setRole(PermissionClusterRead, PermissionClusterUpdate, PermissionClusterExecute)
	check(false)
	setRole(code)
	check(true)
	roles, err := f.service.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(roles, func(role RoleWithPermissions) bool { return role.Role.ID == f.platformRole })
	if i < 0 || !slices.Equal(roles[i].Permissions, []string{code}) {
		t.Fatal("角色列表未正确展示单独授予的带宽管理权限")
	}
	for _, other := range []string{PermissionClusterRead, PermissionClusterUpdate, PermissionClusterExecute, PermissionHostTerminalOpen, PermissionTerminalOpen} {
		allowed, err := f.service.HasPermission(f.ctx, f.user, other)
		if err != nil || allowed {
			t.Fatalf("带宽管理不得同时授予 %s: allowed=%t err=%v", other, allowed, err)
		}
	}
	project, err := FreshProjectPermissions(f.db, f.ctx, f.user.ID, f.project.ID)
	if err != nil || project.Permissions[code] {
		t.Fatalf("项目权限不应包含带宽管理: %v", err)
	}
	if err := f.service.SetUserPermissions(ctx, f.user.ID, UserPermissionOverrides{Deny: []string{code}}); err != nil {
		t.Fatal(err)
	}
	check(false)
	setRole(PermissionClusterRead)
	if err := f.service.SetUserPermissions(ctx, f.user.ID, UserPermissionOverrides{Allow: []string{code}}); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := f.service.SetUserPermissions(ctx, f.user.ID, UserPermissionOverrides{}); err != nil {
		t.Fatal(err)
	}
	check(false)
	admin, err := account.NewService(f.db).CreateAdmin(ctx, "bandwidth-admin", "带宽测试管理员", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := f.service.HasPermission(ctx, admin, code)
	if err != nil || !allowed {
		t.Fatalf("超级管理员缺少带宽管理权限: %v", err)
	}
	fresh, err := FreshPlatformPermissions(f.db, ctx, admin.ID)
	if err != nil || !fresh.Permissions[code] {
		t.Fatalf("超级管理员实时平台权限缺少带宽管理: %v", err)
	}
}
