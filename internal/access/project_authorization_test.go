package access

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

type projectScopeTest struct {
	db                 *gorm.DB
	service            *Service
	admin, member      *model.User
	projectA, projectB *model.Project
	writer, reader     *RoleWithPermissions
}

func projectScopeFixture(t *testing.T) projectScopeTest {
	t.Helper()
	db, s := newRolePolicySyncTestService(t, "project_resource_scope")
	admin := &model.User{ID: uuid.NewString(), Username: "authorization_admin", DepartmentID: database.DefaultDepartmentID, IsActive: true, IsSuperuser: true}
	if err := db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	member, err := s.CreateUser(t.Context(), "authorization_member", "成员", "password", nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateProject(t.Context(), admin, "独立项目甲", "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateProject(t.Context(), admin, "独立项目乙", "", "")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := s.CreateRole(t.Context(), RoleInput{Name: "project_writer", DisplayName: "写入", Permissions: []string{"application.read", "application.update", "project.member.update"}})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := s.CreateRole(t.Context(), RoleInput{Name: "project_reader", DisplayName: "只读", Permissions: []string{"application.read"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserRoles(t.Context(), member.ID, []string{writer.Role.ID}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*model.Project{a, b} {
		if err := s.AddProjectMember(t.Context(), admin, p.ID, member.ID); err != nil {
			t.Fatal(err)
		}
	}
	return projectScopeTest{db, s, admin, member, a, b, writer, reader}
}

func (f projectScopeTest) ctx(user *model.User, p *model.Project) context.Context {
	return database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: user.ID, DepartmentID: p.DepartmentID, ProjectID: p.ID, AllDepartments: user.IsSuperuser})
}

func TestProjectMembershipUsesAccountRulesDespiteLegacyRows(t *testing.T) {
	f := projectScopeFixture(t)
	id := f.projectA.ID
	for _, record := range []any{
		&model.ProjectAuthorization{ID: uuid.NewString(), ProjectID: id, Revision: uuid.NewString()},
		&model.ProjectMemberRole{ID: uuid.NewString(), ProjectID: id, UserID: f.member.ID, RoleID: f.reader.Role.ID},
		&model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: id, UserID: f.member.ID, Permission: "application.update", Effect: model.PermissionDeny},
		&model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: id, UserID: f.member.ID, Permission: "application.delete", Effect: model.PermissionAllow},
	} {
		if err := f.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	service, err := NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	f.service = service
	if err := service.SetUserPermissions(t.Context(), f.member.ID, UserPermissionOverrides{Allow: []string{"application.create"}, Deny: []string{"application.read"}}); err != nil {
		t.Fatal(err)
	}
	sets, err := ProjectPermissionSetsFromDB(f.db, f.member.ID, []string{id, id, f.projectB.ID, uuid.NewString()})
	if err != nil || len(sets) != 2 {
		t.Fatalf("成员范围错误 %v %v", sets, err)
	}
	for _, p := range []*model.Project{f.projectA, f.projectB} {
		ctx := f.ctx(f.member, p)
		fresh, err := FreshProjectPermissions(f.db, ctx, f.member.ID, p.ID)
		if err != nil || !slices.Equal(fresh.Roles, []string{f.writer.Role.ID}) {
			t.Fatalf("账号角色不符 %+v %v", fresh, err)
		}
		session, err := service.CurrentUserPermissions(ctx, f.member)
		if err != nil {
			t.Fatal(err)
		}
		for code, want := range map[string]bool{"application.create": true, "application.update": true, "application.delete": false, "application.read": false} {
			allowed, err := service.HasPermission(ctx, f.member, code)
			if err != nil || allowed != want || fresh.Permissions[code] != want || sets[p.ID][code] != want || slices.Contains(session, code) != want {
				t.Fatalf("%s %s 权限不一致，期望 %v，实际 %v %v %v %v %v", p.Name, code, want, allowed, fresh.Permissions, sets[p.ID], session, err)
			}
		}
	}
	delete(sets[id], "application.update")
	if !sets[f.projectB.ID]["application.update"] {
		t.Fatal("不同项目共享可变权限集合")
	}
	if err := service.DeleteRole(t.Context(), f.reader.Role.ID); err != nil {
		t.Fatalf("旧引用阻碍删除未使用的账号角色 %v", err)
	}
}

func TestProjectMembershipRevocationAndRejoin(t *testing.T) {
	f := projectScopeFixture(t)
	if err := f.service.RemoveProjectMember(t.Context(), f.admin, f.projectA.ID, f.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := FreshProjectPermissions(f.db, f.ctx(f.member, f.projectA), f.member.ID, f.projectA.ID); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("失去成员资格后仍可访问 %v", err)
	}
	for _, p := range []*model.Project{f.projectA, f.projectB} {
		allowed, err := f.service.HasPermission(f.ctx(f.member, p), f.member, "application.update")
		if err != nil || allowed != (p == f.projectB) {
			t.Fatalf("成员变更影响范围不符 %s %v %v", p.Name, allowed, err)
		}
	}
	if err := f.service.AddProjectMember(t.Context(), f.admin, f.projectA.ID, f.member.ID); err != nil {
		t.Fatal(err)
	}
	allowed, err := f.service.HasPermission(f.ctx(f.member, f.projectA), f.member, "application.update")
	if err != nil || !allowed {
		t.Fatalf("重新加入后未按账号角色授权 %v %v", allowed, err)
	}
	// 全局个人拒绝仍然硬限制所有项目。
	if err := f.service.SetUserPermissions(t.Context(), f.member.ID, UserPermissionOverrides{Deny: []string{"application.read"}}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*model.Project{f.projectA, f.projectB} {
		fresh, err := FreshProjectPermissions(f.db, f.ctx(f.member, p), f.member.ID, p.ID)
		if err != nil || fresh.Permissions["application.read"] {
			t.Fatalf("个人拒绝无效: %+v %v", fresh, err)
		}
		allowed, err := f.service.HasPermission(f.ctx(f.member, p), f.member, "application.read")
		if err != nil || allowed {
			t.Fatalf("Casbin个人拒绝无效: %v %v", allowed, err)
		}
	}
	// 超管只依据数据库有效身份，不需要业务成员授权。
	allowed, err = f.service.HasPermission(f.ctx(f.admin, f.projectB), f.admin, "application.update")
	if err != nil || !allowed {
		t.Fatal("超管缺失全部权限", err)
	}
	stale := *f.admin
	if err := f.db.Model(f.admin).Update("is_superuser", false).Error; err != nil {
		t.Fatal(err)
	}
	allowed, err = f.service.HasPermission(f.ctx(&stale, f.projectB), &stale, "application.update")
	if err != nil || allowed {
		t.Fatalf("已降权超管仍可访问: %v %v", allowed, err)
	}
}

func TestStaleAccountPolicyCannotRestoreProjectAccess(t *testing.T) {
	f := projectScopeFixture(t)
	ctx := f.ctx(f.member, f.projectA)
	if err := f.db.Where("user_id = ?", f.member.ID).Delete(&model.UserRole{}).Error; err != nil {
		t.Fatal(err)
	}
	if cached, err := f.service.HasCasbinPermission(ctx, f.member, "application.update"); err != nil || !cached {
		t.Fatal("未保留旧授权用于验证实时复核", err)
	}
	if allowed, err := f.service.HasPermission(ctx, f.member, "application.update"); err != nil || allowed {
		t.Fatal("撤销账号角色后仍可操作", err)
	}
	if permissions, err := f.service.CurrentUserPermissions(ctx, f.member); err != nil || slices.Contains(permissions, "application.update") {
		t.Fatal("身份响应仍包含已撤销的操作", err)
	}
}
