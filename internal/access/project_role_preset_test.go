package access

import (
	"context"
	"testing"

	"edo/internal/model"
)

// 内置角色是全局权限集合：说明必须写清生效条件，不能让用户以为角色绑定了某个项目。
func TestProjectRolePresetDescriptionExplainsScopeWithoutProjectBinding(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "project_role_description")
	if err := service.EnsureProjectRoles(context.Background()); err != nil {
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
	// 历史说明按内置原文收敛，管理员自定义过的文案保持不动。
	if err := db.Model(&model.Role{}).Where("uuid = ?", ProjectOwnerRoleID).Updates(map[string]any{"description": legacyProjectRoleDescription}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.Role{}).Where("uuid = ?", projectDeveloperRoleIDForTest).Updates(map[string]any{"description": "自定义说明"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.EnsureProjectRoles(context.Background()); err != nil {
		t.Fatal(err)
	}
	var owner, developer model.Role
	if err := db.First(&owner, "uuid = ?", ProjectOwnerRoleID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&developer, "uuid = ?", projectDeveloperRoleIDForTest).Error; err != nil {
		t.Fatal(err)
	}
	if owner.Description != projectRoleDescription {
		t.Fatalf("历史内置说明未更新: %q", owner.Description)
	}
	if developer.Description != "自定义说明" {
		t.Fatalf("自定义说明被覆盖: %q", developer.Description)
	}
}
