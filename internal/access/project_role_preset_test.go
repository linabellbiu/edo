package access

import (
	"context"
	"slices"
	"testing"

	"edo/internal/model"
)

// 内置项目角色只在新库首次初始化时写入；之后说明和权限完全由管理员维护。
func TestProjectRolePresetIsSeededOnceAndThenLeftToAdministrators(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "project_role_seed")
	ctx := context.Background()
	if err := service.EnsureProjectRoles(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ProjectOwnerRoleID, projectDeveloperRoleIDForTest, "bbf0404f-7165-5119-8620-194a3fab6c02"} {
		var role model.Role
		if err := db.First(&role, "uuid = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		if role.Description != projectRoleDescription {
			t.Fatalf("内置角色说明未统一: %s=%q", role.DisplayName, role.Description)
		}
	}
	// 管理员修改说明和权限后，重新初始化不得覆盖。
	if err := db.Model(&model.Role{}).Where("uuid = ?", ProjectOwnerRoleID).Updates(map[string]any{"description": "自定义说明"}).Error; err != nil {
		t.Fatal(err)
	}
	developerPermissions, err := service.rolePermissions(ctx, projectDeveloperRoleIDForTest)
	if err != nil {
		t.Fatal(err)
	}
	custom := append(append([]string(nil), developerPermissions...), "delivery_variable.create")
	if _, err := service.UpdateRolePermissions(ctx, projectDeveloperRoleIDForTest, custom); err != nil {
		t.Fatal(err)
	}
	if err := service.EnsureProjectRoles(ctx); err != nil {
		t.Fatal(err)
	}
	var owner model.Role
	if err := db.First(&owner, "uuid = ?", ProjectOwnerRoleID).Error; err != nil {
		t.Fatal(err)
	}
	if owner.Description != "自定义说明" {
		t.Fatalf("重新初始化覆盖了管理员说明: %q", owner.Description)
	}
	after, err := service.rolePermissions(ctx, projectDeveloperRoleIDForTest)
	if err != nil || !slices.Equal(after, uniqueSorted(custom)) {
		t.Fatalf("重新初始化覆盖了管理员配置的角色权限: got=%v want=%v err=%v", after, uniqueSorted(custom), err)
	}
}
