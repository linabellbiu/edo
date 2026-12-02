package access

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/database"
	"edo/internal/model"
)

// 不同部门可以有同名项目（例如各自的「默认项目」），可分配列表必须带上部门名称，避免选择框出现两个一样的选项。
func TestAssignableProjectsDisambiguatesSameNameAcrossDepartments(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "assignable_project_departments")
	now := time.Now().UTC()
	departments := []model.Department{
		{ID: uuid.NewString(), Name: "研发部", IsActive: true, CreatedAt: now, UpdatedAt: now},
		{ID: uuid.NewString(), Name: "运维部", IsActive: true, CreatedAt: now, UpdatedAt: now},
	}
	if err := db.Create(&departments).Error; err != nil {
		t.Fatal(err)
	}
	projects := []model.Project{
		{ID: uuid.NewString(), DepartmentID: departments[0].ID, Name: "默认项目", IsActive: true, IsDefault: true, CreatedAt: now, UpdatedAt: now},
		{ID: uuid.NewString(), DepartmentID: departments[1].ID, Name: "默认项目", IsActive: true, IsDefault: true, CreatedAt: now, UpdatedAt: now},
	}
	if err := db.Create(&projects).Error; err != nil {
		t.Fatal(err)
	}
	admin := model.User{ID: uuid.NewString(), Username: "assignable_admin", DepartmentID: departments[0].ID, IsActive: true, IsSuperuser: true, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	items, err := service.AssignableProjects(context.Background(), &admin)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	sameName := 0
	for _, item := range items {
		if item.DepartmentName == "" {
			t.Fatalf("可分配项目缺少部门名称，无法区分同名项目: %+v", item)
		}
		if item.Name != "默认项目" {
			continue
		}
		sameName++
		names[item.ID] = item.DepartmentName
	}
	// 默认部门自带一个「默认项目」，再加本用例两个部门各自的同名项目。
	if sameName < 3 || names[projects[0].ID] != "研发部" || names[projects[1].ID] != "运维部" {
		t.Fatalf("同名项目未按部门区分: %+v", names)
	}
}

// 放开部门限制后：用户可直接绑定任意部门的启用项目，项目权限按“成员资格 + 角色权限（个人拒绝优先）”生效。
func TestCrossDepartmentProjectBindingAndAccess(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "cross_department_project_binding")
	now := time.Now().UTC()
	deptA := model.Department{ID: uuid.NewString(), Name: "研发部", IsActive: true, CreatedAt: now, UpdatedAt: now}
	deptB := model.Department{ID: uuid.NewString(), Name: "运维部", IsActive: true, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(&[]model.Department{deptA, deptB}).Error; err != nil {
		t.Fatal(err)
	}
	projectB := model.Project{ID: uuid.NewString(), DepartmentID: deptB.ID, Name: "跨部项目", IsActive: true, CreatedAt: now, UpdatedAt: now}
	disabledB := model.Project{ID: uuid.NewString(), DepartmentID: deptB.ID, Name: "停用跨部项目", IsActive: false, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(&[]model.Project{projectB, disabledB}).Error; err != nil {
		t.Fatal(err)
	}
	admin := model.User{ID: uuid.NewString(), Username: "cross_admin", DepartmentID: deptA.ID, IsActive: true, IsSuperuser: true, AuthVersion: 1, CreatedAt: now, UpdatedAt: now}
	deptAdmin := model.User{ID: uuid.NewString(), Username: "dept_admin", DepartmentID: deptA.ID, IsActive: true, AuthVersion: 1, CreatedAt: now, UpdatedAt: now}
	member := model.User{ID: uuid.NewString(), Username: "cross_member", DepartmentID: deptA.ID, IsActive: true, AuthVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(&[]model.User{admin, deptAdmin, member}).Error; err != nil {
		t.Fatal(err)
	}
	role, err := service.CreateRole(context.Background(), RoleInput{
		Name:        "cross_app_reader",
		DisplayName: "应用查看",
		Permissions: []string{"application.read", PermissionUserRead, PermissionUserUpdate},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.SetUserRoles(context.Background(), deptAdmin.ID, []string{role.ID}); err != nil {
		t.Fatal(err)
	}

	// 普通管理员也能看到任意部门已启用项目用于分配，停用项目不可见。
	deptAdminCtx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: deptAdmin.ID, DepartmentID: deptA.ID})
	assignable, err := service.AssignableProjects(deptAdminCtx, &deptAdmin)
	if err != nil {
		t.Fatal(err)
	}
	var foundB, foundDisabled bool
	for _, item := range assignable {
		if item.ID == projectB.ID {
			foundB = item.DepartmentName == "运维部"
		}
		if item.ID == disabledB.ID {
			foundDisabled = true
		}
	}
	if !foundB || foundDisabled {
		t.Fatalf("跨部门可分配项目异常: foundB=%t foundDisabled=%t", foundB, foundDisabled)
	}

	// 禁止新增绑定已停用的项目。
	if err := service.SetUserAccessAndProjectsAs(deptAdminCtx, &deptAdmin, member.ID, []string{role.ID}, &[]string{disabledB.ID}, UserPermissionOverrides{}); !errors.Is(err, ErrUserProjectInvalid) {
		t.Fatalf("停用项目不应允许新增绑定: %v", err)
	}

	// 允许把研发部用户绑定到运维部的启用项目，同时绑定角色。
	if err := service.SetUserAccessAndProjectsAs(deptAdminCtx, &deptAdmin, member.ID, []string{role.ID}, &[]string{projectB.ID}, UserPermissionOverrides{}); err != nil {
		t.Fatalf("跨部门绑定项目失败: %v", err)
	}

	// 成员在 Projects() 与 ResolveProject() 中均可访问跨部门项目，且角色权限生效。
	memberCtx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: member.ID, DepartmentID: deptA.ID})
	projects, err := service.Projects(memberCtx, &member)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].ID != projectB.ID || projects[0].DepartmentName != "运维部" {
		t.Fatalf("成员可见项目未包含跨部门绑定项目: %+v", projects)
	}
	resolved, err := service.ResolveProject(memberCtx, &member, projectB.ID)
	if err != nil || resolved.ID != projectB.ID {
		t.Fatalf("ResolveProject 拒绝了跨部门成员: resolved=%+v err=%v", resolved, err)
	}
	projectCtx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: member.ID, DepartmentID: projectB.DepartmentID, ProjectID: projectB.ID})
	if allowed, err := service.HasPermission(projectCtx, &member, "application.read"); err != nil || !allowed {
		t.Fatalf("跨部门成员项目权限未生效: allowed=%t err=%v", allowed, err)
	}
	if allowed, err := service.HasCurrentProjectPermission(projectCtx, &member, "application.read"); err != nil || !allowed {
		t.Fatalf("跨部门成员实时项目权限未生效: allowed=%t err=%v", allowed, err)
	}
	// 处于跨部门项目上下文时，成员自身的平台权限复核同样正常工作。
	if allowed, err := service.HasPermission(projectCtx, &member, PermissionUserRead); err != nil || !allowed {
		t.Fatalf("跨部门项目上下文误拒了用户自身平台权限: allowed=%t err=%v", allowed, err)
	}

	// 移除成员关系后，立即丧失跨部门项目访问与权限。
	if err := service.RemoveProjectMember(context.Background(), &admin, projectB.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ResolveProject(memberCtx, &member, projectB.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("移除成员后仍能解析项目: %v", err)
	}
	if allowed, err := service.HasCurrentProjectPermission(projectCtx, &member, "application.read"); err != nil || allowed {
		t.Fatalf("移除成员后项目权限未撤销: allowed=%t err=%v", allowed, err)
	}
}
