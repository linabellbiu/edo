package access

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

const projectDeveloperRoleIDForTest = "bbf0404f-7165-5119-8620-194a3fab6c03"

func projectDeveloperExpectedPermissionsForTest() []string {
	result := []string{
		"application.create", "application.update", "application.execute",
		"repository.create", "repository.update",
		"workflow.create", "workflow.update",
		"build_plan.create", "build_plan.update", "pipeline_run.execute",
		// 项目成员默认可以查看系统版本和运行信息，用于登录后的总览页。
		PermissionSystemRead,
	}
	for _, item := range Catalog() {
		if ProjectPermission(item.Code) && item.Action == "read" && !item.Dangerous {
			result = append(result, item.Code)
		}
	}
	return uniqueSorted(result)
}

func TestProjectDeveloperPresetLeastPrivilege(t *testing.T) {
	_, service := newRolePolicySyncTestService(t, "developer_least_privilege")
	if err := service.EnsureProjectRoles(context.Background()); err != nil {
		t.Fatal(err)
	}
	permissions, err := service.rolePermissions(context.Background(), projectDeveloperRoleIDForTest)
	if err != nil {
		t.Fatal(err)
	}
	if want := projectDeveloperExpectedPermissionsForTest(); !slices.Equal(permissions, want) {
		t.Fatalf("默认项目开发角色必须仅包含安全查看和明确列出的开发动作: got=%v want=%v", permissions, want)
	}
	if !slices.Contains(permissions, PermissionSystemRead) {
		t.Fatal("默认项目开发角色缺少系统运行信息查看权限")
	}
	for _, item := range Catalog() {
		if slices.Contains(permissions, item.Code) && !ProjectPermission(item.Code) && item.Code != PermissionSystemRead {
			t.Errorf("默认项目开发角色包含未登记的平台权限: %s", item.Code)
		}
	}
}

// 项目开发成员不依赖项目成员资格即可查看系统运行信息；平台管理能力仍不授予。
func TestProjectDeveloperPresetAllowsSystemReadWithoutProjectMembership(t *testing.T) {
	_, service := newRolePolicySyncTestService(t, "developer_system_read")
	ctx := context.Background()
	if err := service.EnsureProjectRoles(ctx); err != nil {
		t.Fatal(err)
	}
	user, err := service.CreateUser(ctx, "preset-developer-system-read", "仅开发角色", "correct horse battery staple", []string{projectDeveloperRoleIDForTest})
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := service.HasPermission(ctx, user, PermissionSystemRead)
	if err != nil || !allowed {
		t.Fatalf("项目开发成员应能查看系统运行信息: allowed=%v err=%v", allowed, err)
	}
	for _, code := range []string{"user.update", "role.update", "config.update", "monitor.read", PermissionAuditRead, "host.terminal.open"} {
		allowed, err := service.HasPermission(ctx, user, code)
		if err != nil || allowed {
			t.Fatalf("项目开发成员不应获得平台管理权限: code=%s allowed=%v err=%v", code, allowed, err)
		}
	}
}

func TestProjectDeveloperPresetDoesNotInheritNewWriteActions(t *testing.T) {
	for _, code := range []string{
		"environment_policy.update", "deployment.create", "deployment.update", "cluster.create", "cluster.update",
		"delivery_variable.create", "delivery_variable.update", "application_database.create", "application_database.update",
		"host.terminal.open", "terminal.open", "deployment.review", "user.update",
		"application.sensitive.create", "workflow.sensitive.update", "future_resource.create", "future_resource.update",
	} {
		if projectDeveloperWritePermission(code) {
			t.Errorf("新权限或敏感写动作被默认开发角色自动继承: %s", code)
		}
	}
}

func projectDeveloperRowsForTest(t *testing.T, db *gorm.DB, roleID string) []model.RolePermission {
	t.Helper()
	var rows []model.RolePermission
	if err := db.Where("role_id = ?", roleID).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

// 管理员调整内置开发角色后，重新初始化不得再覆盖为模板权限。
func TestProjectDeveloperPresetKeepsAdministratorChanges(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "developer_admin_changes")
	ctx := context.Background()
	if err := service.EnsureProjectRoles(ctx); err != nil {
		t.Fatal(err)
	}
	admin := &model.User{ID: "root", DepartmentID: database.DefaultDepartmentID, IsSuperuser: true, IsActive: true}
	project, err := service.CreateProject(ctx, admin, "开发角色自定义验证", "", "")
	if err != nil {
		t.Fatal(err)
	}
	developer, err := service.CreateUser(ctx, "preset-developer", "默认开发成员", "correct horse battery staple", []string{projectDeveloperRoleIDForTest})
	if err != nil {
		t.Fatal(err)
	}
	if err := grantProjectRole(ctx, service, admin, project.ID, developer.ID, projectDeveloperRoleIDForTest); err != nil {
		t.Fatal(err)
	}
	var originalMembers []model.ProjectMember
	if err := db.Order("id ASC").Find(&originalMembers).Error; err != nil {
		t.Fatal(err)
	}
	var originalPlatformRoles []model.UserRole
	if err := db.Order("id ASC").Find(&originalPlatformRoles).Error; err != nil {
		t.Fatal(err)
	}
	originalOwnerPermissions := projectDeveloperRowsForTest(t, db, ProjectOwnerRoleID)
	originalViewerPermissions := projectDeveloperRowsForTest(t, db, "bbf0404f-7165-5119-8620-194a3fab6c02")
	// 管理员在角色页显式调整：移除一个默认开发动作，增加项目写动作和平台只读权限。
	custom := make([]string, 0, len(projectDeveloperExpectedPermissionsForTest())+2)
	for _, code := range projectDeveloperExpectedPermissionsForTest() {
		if code != "application.execute" {
			custom = append(custom, code)
		}
	}
	custom = append(custom, "environment_policy.update", PermissionAuditRead)
	if _, err := service.UpdateRolePermissions(ctx, projectDeveloperRoleIDForTest, custom); err != nil {
		t.Fatal(err)
	}
	stable := projectDeveloperRowsForTest(t, db, projectDeveloperRoleIDForTest)
	if err := service.EnsureProjectRoles(ctx); err != nil {
		t.Fatal(err)
	}
	if after := projectDeveloperRowsForTest(t, db, projectDeveloperRoleIDForTest); !reflect.DeepEqual(stable, after) {
		t.Fatal("重新初始化覆盖了管理员配置的角色权限")
	}
	permissions, err := service.rolePermissions(ctx, projectDeveloperRoleIDForTest)
	if err != nil || !slices.Equal(permissions, uniqueSorted(custom)) {
		t.Fatalf("重新初始化改写了角色权限: permissions=%v err=%v", permissions, err)
	}
	for _, other := range []struct {
		id          string
		permissions []model.RolePermission
	}{
		{ProjectOwnerRoleID, originalOwnerPermissions},
		{"bbf0404f-7165-5119-8620-194a3fab6c02", originalViewerPermissions},
	} {
		if after := projectDeveloperRowsForTest(t, db, other.id); !reflect.DeepEqual(other.permissions, after) {
			t.Errorf("重新初始化改动了其他角色: role_id=%s", other.id)
		}
	}
	var currentMembers []model.ProjectMember
	if err := db.Order("id ASC").Find(&currentMembers).Error; err != nil || !reflect.DeepEqual(originalMembers, currentMembers) {
		t.Fatalf("重新初始化改变了合法项目成员关联: err=%v", err)
	}
	var currentPlatformRoles []model.UserRole
	if err := db.Order("id ASC").Find(&currentPlatformRoles).Error; err != nil || !reflect.DeepEqual(originalPlatformRoles, currentPlatformRoles) {
		t.Fatalf("重新初始化改变了已有角色关联: err=%v", err)
	}
	scope := database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: project.ID, DepartmentID: developer.DepartmentID, UserID: developer.ID})
	for code, want := range map[string]bool{"application.execute": false, "environment_policy.update": true, PermissionAuditRead: true, "user.update": false} {
		allowed, err := service.HasPermission(scope, developer, code)
		if err != nil || allowed != want {
			t.Errorf("管理员调整后的 Casbin 权限不一致: permission=%s allowed=%v want=%v err=%v", code, allowed, want, err)
		}
	}
}

// 首次播种失败时必须回滚，不能留下部分角色或部分权限。
func TestProjectRoleSeedFailureRollsBack(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "developer_seed_rollback")
	ctx := context.Background()
	if err := db.Callback().Create().Before("gorm:create").Register("test:developer-seed-fail", func(tx *gorm.DB) {
		if tx.Statement.Table == "role_permissions" {
			tx.AddError(context.DeadlineExceeded)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Create().Remove("test:developer-seed-fail") })
	if err := service.EnsureProjectRoles(ctx); err == nil {
		t.Fatal("默认角色权限写入失败被忽略")
	}
	var roles int64
	if err := db.Model(&model.Role{}).Count(&roles).Error; err != nil {
		t.Fatal(err)
	}
	if roles != 0 {
		t.Fatalf("播种失败后残留角色记录: roles=%d", roles)
	}
	if err := db.Callback().Create().Before("gorm:create").Remove("test:developer-seed-fail"); err != nil {
		t.Fatal(err)
	}
	if err := service.EnsureProjectRoles(ctx); err != nil {
		t.Fatal(err)
	}
	permissions, err := service.rolePermissions(ctx, projectDeveloperRoleIDForTest)
	if err != nil || !slices.Equal(permissions, projectDeveloperExpectedPermissionsForTest()) {
		t.Fatalf("恢复后可正常播种默认开发角色: permissions=%v err=%v", permissions, err)
	}
}
