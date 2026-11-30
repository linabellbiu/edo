package access

import (
	"context"
	"errors"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
)

func TestProjectMembershipGatesGlobalRoles(t *testing.T) {
	_, s := newRolePolicySyncTestService(t, "project_roles_isolation")
	ctx := context.Background()
	admin := &model.User{ID: "root", DepartmentID: database.DefaultDepartmentID, IsSuperuser: true, IsActive: true}
	a, err := s.CreateProject(ctx, admin, "项目 A", "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateProject(ctx, admin, "项目 B", "", "")
	if err != nil {
		t.Fatal(err)
	}
	global, err := s.CreateRole(ctx, RoleInput{Name: "global-builder", DisplayName: "平台角色", Permissions: []string{"application.create", "user.update"}})
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(ctx, "project-user", "项目成员", "correct horse battery staple", []string{global.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 角色与项目互不绑定：不是成员时，项目内的角色权限不生效。
	if _, err = s.ResolveProject(ctx, user, a.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("非成员仍能解析项目: %v", err)
	}
	scope := func(id string) context.Context {
		return database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: id})
	}
	check := func(project, code string, want bool) {
		t.Helper()
		got, e := s.HasPermission(scope(project), user, code)
		if e != nil || got != want {
			t.Fatalf("project=%s permission=%s got=%v want=%v err=%v", project, code, got, want, e)
		}
	}
	check(a.ID, "application.create", false)
	check(a.ID, "user.update", true) // 平台权限不依赖项目范围。
	if err = s.AddProjectMember(ctx, admin, a.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	check(a.ID, "application.create", true) // 加入项目后全局角色在项目内生效。
	check(b.ID, "application.create", false)
	projects, err := s.Projects(ctx, user)
	if err != nil || len(projects) != 1 || projects[0].ID != a.ID {
		t.Fatalf("成员只能读取已加入的项目: projects=%v err=%v", projects, err)
	}
	if projects[0].DepartmentID != user.DepartmentID || projects[0].DepartmentName == "" {
		t.Fatalf("项目列表应提供已授权项目的部门名称: %+v", projects[0])
	}
	if err = s.SetUserPermissions(ctx, user.ID, UserPermissionOverrides{Deny: []string{"application.create"}}); err != nil {
		t.Fatal(err)
	}
	check(a.ID, "application.create", false)
	if err = s.RemoveProjectMember(ctx, admin, a.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ResolveProject(ctx, user, a.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("移除成员后仍能解析项目: %v", err)
	}
	check(a.ID, "application.create", false)
	var memberCount int64
	s.db.Model(&model.ProjectMember{}).Where("project_id = ? AND user_id = ?", a.ID, user.ID).Count(&memberCount)
	if memberCount != 0 {
		t.Fatal("成员关系未删除")
	}
}

func TestProjectMemberManagementRequiresMembershipAndPermission(t *testing.T) {
	_, s := newRolePolicySyncTestService(t, "project_delegation")
	ctx := context.Background()
	admin := &model.User{ID: "root", IsSuperuser: true, DepartmentID: database.DefaultDepartmentID}
	p, err := s.CreateProject(ctx, admin, "委派测试", "", "")
	if err != nil {
		t.Fatal(err)
	}
	memberManager, err := s.CreateRole(ctx, RoleInput{Name: "member-manager", DisplayName: "成员管理员", Permissions: []string{"project.member.update", "application.read"}})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.CreateUser(ctx, "limited-actor", "有限管理员", "correct horse battery staple", nil)
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.CreateUser(ctx, "limited-target", "目标成员", "correct horse battery staple", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.AddProjectMember(ctx, actor, p.ID, target.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("非成员仍能管理项目成员: %v", err)
	}
	if err = s.AddProjectMember(ctx, admin, p.ID, actor.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.AddProjectMember(ctx, actor, p.ID, target.ID); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("没有成员管理权限仍能加入成员: %v", err)
	}
	if err = s.SetUserRoles(ctx, actor.ID, []string{memberManager.ID}); err != nil {
		t.Fatal(err)
	}
	if err = s.AddProjectMember(ctx, actor, p.ID, target.ID); err != nil {
		t.Fatalf("成员管理员不能加入成员: %v", err)
	}
	if err = s.RemoveProjectMember(ctx, actor, p.ID, actor.ID); !errors.Is(err, ErrSelfAccessUpdate) {
		t.Fatalf("不能调整自己的项目访问: %v", err)
	}
}

func TestRolePermissionEditAppliesAcrossProjectsAndDisablesMembersOnSyncFailure(t *testing.T) {
	_, s := newRolePolicySyncTestService(t, "project_role_platform_boundary")
	ctx := context.Background()
	admin := &model.User{ID: "root", DepartmentID: database.DefaultDepartmentID, IsSuperuser: true}
	p, err := s.CreateProject(ctx, admin, "平台边界", "", "")
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.CreateRole(ctx, RoleInput{Name: "project-custom", DisplayName: "项目角色", Permissions: []string{"application.read"}})
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(ctx, "project-only", "项目成员", "correct horse battery staple", []string{role.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.AddProjectMember(ctx, admin, p.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	scope := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: p.ID})
	if allowed, err := s.HasPermission(scope, user, "user.update"); err != nil || allowed {
		t.Fatalf("未配置平台权限前不应放行: %v %v", allowed, err)
	}
	if _, err = s.UpdateRolePermissions(ctx, role.ID, []string{"application.read", "user.update"}); err != nil {
		t.Fatal(err)
	}
	// 角色是全局权限包：编辑后立即在项目上下文与平台上下文同时生效。
	allowed, err := s.HasPermission(scope, user, "user.update")
	if err != nil || !allowed {
		t.Fatalf("角色权限编辑后没有立即生效: %v %v", allowed, err)
	}
	s.watcher = failingRoleWatcher{}
	if _, err = s.UpdateRolePermissions(ctx, role.ID, []string{}); !errors.Is(err, ErrRolePermissionsSyncDisabled) {
		t.Fatal(err)
	}
	var stored model.User
	if err = s.db.First(&stored, "uuid = ?", user.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.IsActive {
		t.Fatal("策略同步失败未安全停用角色成员")
	}
}
