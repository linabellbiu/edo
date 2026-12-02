package access

import (
	"context"
	"slices"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
)

func TestK3sUninstallPermissionRequiresExplicitProjectGrant(t *testing.T) {
	if !IsKnown(PermissionK3sUninstall) || ProjectPermission(PermissionK3sUninstall) {
		t.Fatal("K3s 卸载必须登记为独立平台权限")
	}
	found := false
	for _, item := range Catalog() {
		if item.Code == PermissionK3sUninstall {
			found = true
			if !item.Dangerous || item.Action != "uninstall" || item.Scope != "platform" {
				t.Fatalf("K3s 卸载的权限元数据不安全: %+v", item)
			}
		}
	}
	if !found {
		t.Fatal("角色配置目录缺少 K3s 卸载权限")
	}
	for legacy, permissions := range LegacyPermissionExpansions {
		if slices.Contains(permissions, PermissionK3sUninstall) {
			t.Fatalf("旧聚合权限不得自动获得卸载: %s", legacy)
		}
	}
	_, service := newRolePolicySyncTestService(t, "k3s_uninstall_grant")
	ctx := context.Background()
	role, err := service.CreateRole(ctx, RoleInput{Name: "k3s-uninstall-grantee", DisplayName: "卸载授权角色", Permissions: []string{PermissionClusterRead}})
	if err != nil {
		t.Fatal(err)
	}
	permissions, err := service.rolePermissions(ctx, role.ID)
	if err != nil || slices.Contains(permissions, PermissionK3sUninstall) {
		t.Fatalf("新角色不得自动获得卸载权限: permissions=%v err=%v", permissions, err)
	}
	// 管理员显式授予后必须保留，不被其他流程改写。
	if _, err := service.UpdateRolePermissions(ctx, role.ID, append(permissions, PermissionK3sUninstall)); err != nil {
		t.Fatal(err)
	}
	permissions, err = service.rolePermissions(ctx, role.ID)
	if err != nil || !slices.Contains(permissions, PermissionK3sUninstall) {
		t.Fatalf("管理员明确授予的卸载权限丢失: %v", err)
	}
}

func TestK3sUninstallProjectIsolationAndExplicitDeny(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "k3s_uninstall_scope")
	ctx := context.Background()
	admin := &model.User{ID: "root", DepartmentID: database.DefaultDepartmentID, IsSuperuser: true, IsActive: true}
	a, err := service.CreateProject(ctx, admin, "卸载授权项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := service.CreateProject(ctx, admin, "未授权项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	role, err := service.CreateRole(ctx, RoleInput{Name: "k3s-uninstall-only", DisplayName: "仅 K3s 卸载", Permissions: []string{PermissionClusterRead, PermissionK3sUninstall}})
	if err != nil {
		t.Fatal(err)
	}
	user, err := service.CreateUser(ctx, "k3s-uninstall-member", "卸载成员", "correct horse battery staple", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := grantProjectRole(ctx, service, admin, a.ID, user.ID, role.ID); err != nil {
		t.Fatal(err)
	}
	scope := func(projectID string) context.Context {
		return database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: projectID})
	}
	check := func(projectID, permission string, want bool) {
		t.Helper()
		allowed, err := service.HasPermission(scope(projectID), user, permission)
		if err != nil || allowed != want {
			t.Fatalf("项目卸载授权不符: project=%s permission=%s allowed=%t want=%t err=%v", projectID, permission, allowed, want, err)
		}
	}
	check("", PermissionK3sUninstall, true)
	check(a.ID, PermissionK3sUninstall, true)
	check(a.ID, PermissionClusterCreate, false)
	check(a.ID, "kubernetes.node.create", false)
	// K3s 卸载属于基础设施平台权限，不依赖项目成员资格。
	check(b.ID, PermissionK3sUninstall, true)
	if err := service.SetUserPermissions(ctx, user.ID, UserPermissionOverrides{Deny: []string{PermissionK3sUninstall}}); err != nil {
		t.Fatal(err)
	}
	check("", PermissionK3sUninstall, false)
	check(a.ID, PermissionK3sUninstall, false)
	fresh, err := FreshPlatformPermissions(db, scope(""), user.ID)
	if err != nil || fresh.Permissions[PermissionK3sUninstall] {
		t.Fatalf("实时权限复核不得忽略个人拒绝: %v", err)
	}
}
