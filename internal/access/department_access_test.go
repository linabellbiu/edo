package access

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestDepartmentAccessScopedInvalidationAndFailClosed(t *testing.T) {
	ctx := t.Context()
	db := testutil.NewDatabase(t)
	other := model.Department{ID: uuid.NewString(), Name: "独立部门"}
	admin := model.User{ID: uuid.NewString(), Username: "operator", IsSuperuser: true}
	member := model.User{ID: uuid.NewString(), Username: "member"}
	outsider := model.User{ID: uuid.NewString(), Username: "outsider", DepartmentID: other.ID}
	for _, row := range []any{&other, &admin, &member, &outsider} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	service, err := NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	role, err := service.CreateRole(ctx, RoleInput{Name: "team-reader", DisplayName: "部门读者", Permissions: []string{PermissionAuditRead}})
	if err != nil {
		t.Fatal(err)
	}
	item, err := service.DepartmentAccess(ctx, &admin, admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	item.RoleIDs = []string{role.ID}
	item.PermissionOverrides.Allow = []string{PermissionRoleRead}
	stale := admin
	stale.AuthVersion++
	if _, err := service.SetDepartmentAccess(ctx, &stale, admin.DepartmentID, *item); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("不应允许过期身份修改授权: %v", err)
	}
	mismatched := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: member.ID, AllDepartments: true})
	if _, err := service.DepartmentAccess(mismatched, &admin, admin.DepartmentID); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("身份不一致时不应允许读取授权: %v", err)
	}
	sub := accessInvalidationBus(t, service, admin.ID, member.ID, outsider.ID)
	saved, err := service.SetDepartmentAccess(ctx, &admin, admin.DepartmentID, *item)
	if err != nil {
		t.Fatal(err)
	}
	accessExpectScopedInvalidation(t, sub[member.ID], member.ID)
	accessExpectNoInvalidation(t, sub[admin.ID], "超级管理员不继承部门授权")
	accessExpectNoInvalidation(t, sub[outsider.ID], "其他部门不受影响")
	if _, err := service.UpdateRolePermissions(ctx, role.ID, []string{PermissionUserRead}); err != nil {
		t.Fatal(err)
	}
	accessExpectScopedInvalidation(t, sub[member.ID], member.ID)
	if _, err := service.SetDepartmentAccess(ctx, &admin, admin.DepartmentID, *saved); err != nil {
		t.Fatal(err)
	}
	accessExpectNoInvalidation(t, sub[member.ID], "授权未变化")
	service.watcher = failingRoleWatcher{}
	saved.PermissionOverrides.Allow = []string{}
	committed, err := service.SetDepartmentAccess(ctx, &admin, admin.DepartmentID, *saved)
	if !errors.Is(err, ErrDepartmentAccessSyncDisabled) || committed == nil {
		t.Fatalf("提交后同步失败应安全停用: %v", err)
	}
	stored, err := service.DepartmentAccess(ctx, &admin, admin.DepartmentID)
	if err != nil || !slices.Equal(stored.RoleIDs, []string{role.ID}) || len(stored.PermissionOverrides.Allow) != 0 {
		t.Fatalf("同步失败不应还原已撤销的授权: %v %+v", err, stored)
	}
	var disabled []string
	if err := db.Model(&model.User{}).Where("is_active = ?", false).Pluck("uuid", &disabled).Error; err != nil || !slices.Equal(disabled, []string{member.ID}) {
		t.Fatalf("故障停用范围错误: %v %v", disabled, err)
	}
	version := member.AuthVersion
	if err := db.First(&member, "uuid = ?", member.ID).Error; err != nil || member.AuthVersion != version+1 {
		t.Fatalf("未撤销旧会话: %v", err)
	}
}
