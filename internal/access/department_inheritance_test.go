package access

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"edo/internal/account"
	"edo/internal/database"
	"edo/internal/model"
)

func TestDepartmentInheritancePreservesPersonalGrantsOnTransfer(t *testing.T) {
	ctx := t.Context()
	f := newCurrentPermissionFixture(t)
	db, service, user := f.db, f.service, f.user
	admin := model.User{ID: uuid.NewString(), Username: "dept-admin", IsSuperuser: true}
	child := model.Department{ID: uuid.NewString(), Name: "直属子部门", ParentID: user.DepartmentID}
	for _, row := range []any{&admin, &child} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	assign := func(departmentID string, roles, allow, deny []string) {
		t.Helper()
		adminCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: admin.ID, AllDepartments: true})
		item, err := service.DepartmentAccess(adminCtx, &admin, departmentID)
		if err != nil {
			t.Fatal(err)
		}
		item.RoleIDs = roles
		item.PermissionOverrides = UserPermissionOverrides{Allow: allow, Deny: deny}
		if _, err := service.SetDepartmentAccess(adminCtx, &admin, departmentID, *item); err != nil {
			t.Fatal(err)
		}
	}
	// 两个角色的一部分来自个人和部门的重复授权，另一部分仅从部门继承。
	assign(user.DepartmentID, []string{f.platformRole, f.projectRole}, []string{PermissionUserRead, "project.member.update"}, []string{PermissionAuditRead, "workflow.update"})
	assign(child.ID, []string{}, []string{PermissionSystemRead}, []string{})
	personal := UserPermissionOverrides{Allow: []string{PermissionAuditRead, PermissionRoleCreate, "workflow.update"}, Deny: []string{PermissionUserRead}}
	if err := service.SetUserAccessAs(ctx, &admin, user.ID, []string{f.platformRole}, personal); err != nil {
		t.Fatal(err)
	}
	check := func(code string, want bool) {
		t.Helper()
		got, err := service.HasPermission(f.ctx, user, code)
		if err != nil || got != want {
			t.Fatalf("%s 权限错误，得到 %t 期望 %t，%v", code, got, want, err)
		}
	}
	check(PermissionSystemRead, false)
	check(PermissionAuditRead, false)
	check(PermissionUserRead, false)
	check(PermissionRoleCreate, true)
	check("workflow.update", false)
	check("application.read", true)
	if ok, err := usableProjectManager(db, user.ID); err != nil || !ok {
		t.Fatalf("部门授予的项目成员管理权限未生效: %v", err)
	}
	counts, used, err := service.roleMemberSummary(ctx, []string{f.platformRole, f.projectRole})
	if err != nil || counts[f.platformRole] != 1 || counts[f.projectRole] != 1 || !used[f.projectRole] {
		t.Fatalf("成员重复计数或遗漏继承角色: %v %v %v", counts, used, err)
	}
	fresh, err := FreshProjectPermissions(db, f.ctx, user.ID, f.project.ID)
	if err != nil || len(fresh.Roles) != 2 || fresh.Permissions["workflow.update"] || !fresh.Permissions["application.read"] {
		t.Fatalf("项目实时权限与账号权限不一致: %+v %v", fresh, err)
	}
	sets, err := ProjectPermissionSetsFromDB(db, user.ID, []string{f.project.ID, database.GlobalDefaultProjectID()})
	if err != nil || len(sets) != 1 || sets[f.project.ID]["workflow.update"] || !sets[f.project.ID]["application.read"] {
		t.Fatalf("批量项目授权错误或跨项目泄露: %v %v", sets, err)
	}
	accounts := account.NewService(db)
	if err := service.SetUserDepartment(ctx, accounts, user.ID, child.ID); err != nil {
		t.Fatal(err)
	}
	user, err = accounts.FindByID(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	check(PermissionRoleRead, true)
	check(PermissionRoleCreate, true)
	check(PermissionAuditRead, true)
	check(PermissionUserRead, false)
	check(PermissionSystemRead, true)
	check("project.member.update", false)
	check("workflow.update", true)
	fresh, err = FreshProjectPermissions(db, f.ctx, user.ID, f.project.ID)
	if err != nil || !slices.Equal(fresh.Roles, []string{f.platformRole}) {
		t.Fatalf("调离后未正确移除部门角色: %+v %v", fresh, err)
	}
	if err := service.DeleteRole(ctx, f.projectRole); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("无普通成员的部门仍绑定角色，不应允许删除: %v", err)
	}
}

func TestDepartmentGrantRevocationAndDelegation(t *testing.T) {
	f := newCurrentPermissionFixture(t)
	db, service, user := f.db, f.service, f.user
	ctx := t.Context()
	target := model.User{ID: uuid.NewString(), Username: "dept-peer"}
	for _, row := range []any{&target,
		&model.DepartmentPermission{DepartmentID: user.DepartmentID, Permission: PermissionUserUpdate, Effect: model.PermissionAllow},
		&model.DepartmentPermission{DepartmentID: user.DepartmentID, Permission: PermissionUserCreate, Effect: model.PermissionAllow},
		&model.DepartmentPermission{DepartmentID: user.DepartmentID, Permission: PermissionUserPasswordReset, Effect: model.PermissionAllow},
		&model.DepartmentRole{DepartmentID: user.DepartmentID, RoleID: f.platformRole},
		&model.UserPermission{UserID: user.ID, Permission: PermissionAuditRead, Effect: model.PermissionDeny},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := service.enforcer.LoadPolicy(); err != nil {
		t.Fatal(err)
	}
	if ok, err := service.HasPermission(ctx, user, PermissionUserCreate); err != nil || !ok {
		t.Fatalf("未获得部门允许: %v", err)
	}
	if _, err := service.CreateUserInDepartmentAs(ctx, user, "dept-bypass", "", "correct horse battery staple", user.DepartmentID, nil); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("个人拒绝的权限不应通过创建新成员间接取得: %v", err)
	}
	if err := service.SetUserAccessAs(ctx, user, target.ID, nil, UserPermissionOverrides{}); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("委派不能忽略目标继承的敏感权限: %v", err)
	}
	if ids, err := passwordResetTargets(db, user, []string{target.ID}); err != nil || len(ids) != 0 {
		t.Fatalf("改密检查遗漏继承授权: %v %v", ids, err)
	}
	// 模拟别的实例已撤销部门配置，但当前实例仍持有旧策略。
	if err := db.Delete(&model.DepartmentPermission{}, "department_id = ?", user.DepartmentID).Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := service.HasPermission(ctx, user, PermissionUserCreate); err != nil || ok {
		t.Fatalf("旧缓存不应放行已撤销的部门权限: %v", err)
	}
}
