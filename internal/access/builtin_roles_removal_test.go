package access

import (
	"context"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
)

// 服务初始化和创建项目都不再创建或分配内置角色。
func TestServiceDoesNotProvisionOrAssignBuiltinRoles(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "no_builtin_roles")
	ctx := context.Background()
	var roleCount int64
	if err := db.Model(&model.Role{}).Count(&roleCount).Error; err != nil {
		t.Fatal(err)
	}
	if roleCount != 0 {
		t.Fatalf("初始化后不应存在内置角色: count=%d", roleCount)
	}
	now := time.Now().UTC()
	creator := &model.User{ID: "creator-no-role", Username: "creator-no-role", Nickname: "无角色创建人", DepartmentID: database.DefaultDepartmentID, IsActive: true, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(creator).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateProject(ctx, creator, "无自动角色项目", "", ""); err != nil {
		t.Fatal(err)
	}
	var members, userRoles int64
	if err := db.Model(&model.ProjectMember{}).Where("user_id = ?", creator.ID).Count(&members).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.UserRole{}).Where("user_id = ?", creator.ID).Count(&userRoles).Error; err != nil {
		t.Fatal(err)
	}
	if members != 1 || userRoles != 0 {
		t.Fatalf("创建项目不应自动分配角色: members=%d roles=%d", members, userRoles)
	}
}
