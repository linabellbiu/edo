package access

import (
	"context"
	"slices"
	"testing"

	"edo/internal/testutil"

	"edo/internal/database"
)

func TestRoleBasicAndPermissionUpdatesAreIndependent(t *testing.T) {
	ctx := context.Background()
	db, err := testutil.OpenDatabase(t)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer database.Close(db)
	if err := database.Migrate(ctx, db); err != nil {
		t.Fatalf("迁移测试数据库失败: %v", err)
	}
	service, err := NewService(db)
	if err != nil {
		t.Fatalf("初始化权限服务失败: %v", err)
	}

	role, err := service.CreateRole(ctx, RoleInput{
		Name: "independent-role", DisplayName: "原名称", Description: "原说明",
		Permissions: []string{PermissionRoleRead},
	})
	if err != nil {
		t.Fatalf("创建角色失败: %v", err)
	}
	role, err = service.UpdateRoleBasic(ctx, role.ID, RoleBasicInput{
		Name: "independent-role-renamed", DisplayName: "新名称", Description: "新说明",
	})
	if err != nil {
		t.Fatalf("独立更新角色基本信息失败: %v", err)
	}
	if !slices.Equal(role.Permissions, []string{PermissionRoleRead}) {
		t.Fatalf("更新基本信息覆盖了角色权限: %v", role.Permissions)
	}

	role, err = service.UpdateRolePermissions(ctx, role.ID, []string{PermissionUserRead})
	if err != nil {
		t.Fatalf("独立更新角色权限失败: %v", err)
	}
	if role.Name != "independent-role-renamed" || role.DisplayName != "新名称" || role.Description != "新说明" {
		t.Fatalf("更新权限覆盖了角色基本信息: %+v", role.Role)
	}
	if !slices.Equal(role.Permissions, []string{PermissionUserRead}) {
		t.Fatalf("角色权限未独立更新: %v", role.Permissions)
	}

	role, err = service.UpdateRole(ctx, role.ID, RoleInput{
		Name: "legacy-role-update", DisplayName: "兼容更新", Description: "旧接口仍可用",
		Permissions: []string{PermissionAuditRead},
	})
	if err != nil {
		t.Fatalf("兼容的整包角色更新失败: %v", err)
	}
	if role.Name != "legacy-role-update" || !slices.Equal(role.Permissions, []string{PermissionAuditRead}) {
		t.Fatalf("兼容的整包角色更新结果错误: %+v permissions=%v", role.Role, role.Permissions)
	}
}

func TestNormalizeRoleBasicInputAcceptsUUIDAndCustomNames(t *testing.T) {
	validCases := []struct {
		input string
		want  string
	}{
		{input: "3fa85f64-5717-4562-b3fc-2c963f66afa6", want: "3fa85f64-5717-4562-b3fc-2c963f66afa6"},
		{input: "  0F1E2D3C-4B5A-4968-8776-655443322110  ", want: "0f1e2d3c-4b5a-4968-8776-655443322110"},
		{input: "release_manager", want: "release_manager"},
		{input: "ops-role.v1", want: "ops-role.v1"},
	}
	for _, tc := range validCases {
		got, err := normalizeRoleBasicInput(RoleBasicInput{
			Name: tc.input, DisplayName: "测试角色",
		})
		if err != nil {
			t.Fatalf("期望角色标识 %q 合法，却失败: %v", tc.input, err)
		}
		if got.Name != tc.want {
			t.Fatalf("角色标识规范化不匹配: input=%q got=%q want=%q", tc.input, got.Name, tc.want)
		}
	}

	invalidNames := []string{
		"",
		"ab",
		"-bad-start",
		".bad-start",
		"_bad-start",
		"has space",
		"中文标识",
		"bad/slash",
	}
	for _, name := range invalidNames {
		if _, err := normalizeRoleBasicInput(RoleBasicInput{Name: name, DisplayName: "测试角色"}); err == nil {
			t.Fatalf("期望角色标识 %q 被拒绝，却通过校验", name)
		}
	}
}
