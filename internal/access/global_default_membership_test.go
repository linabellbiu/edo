package access

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestGlobalDefaultMembershipQualificationAndFreshPermissions(t *testing.T) {
	db, s := newRolePolicySyncTestService(t, "global_default_access")
	admin := &model.User{ID: uuid.NewString(), Username: "fallback_admin", DepartmentID: database.DefaultDepartmentID, IsActive: true, IsSuperuser: true}
	department := model.Department{ID: uuid.NewString(), Name: "合成异部门", IsActive: true}
	for _, row := range []any{admin, &department} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	role, err := s.CreateRole(t.Context(), RoleInput{Name: "fallback_reader", DisplayName: "合成兜底角色", Permissions: []string{"application.read", "project.member.update", "project.update"}})
	if err != nil {
		t.Fatal(err)
	}
	member, err := s.CreateUserInDepartment(t.Context(), "fallback_member", "合成成员", "password", department.ID, []string{role.Role.ID})
	if err != nil {
		t.Fatal(err)
	}
	var fallback model.Project
	if err := db.First(&fallback, "uuid = ?", database.GlobalDefaultProjectID()).Error; err != nil {
		t.Fatal(err)
	}
	ctx := projectContext(t.Context(), member, &fallback)
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if scope.DepartmentID != department.ID || scope.AllDepartments {
		t.Fatalf("默认范围扩大: %+v", scope)
	}
	if err := s.reloadPolicy("test_fallback"); err != nil {
		t.Fatal(err)
	}
	allowed, err := s.HasPermission(ctx, member, "application.read")
	if err != nil || !allowed {
		t.Fatalf("继承兜底权限: %v %v", allowed, err)
	}
	if _, err := FreshProjectPermissions(db, ctx, member.ID, fallback.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveProject(t.Context(), member, fallback.ID); err != nil {
		t.Fatal(err)
	}
	access, err := s.ProjectAccess(t.Context(), member, fallback.ID)
	if err != nil || len(access.Members) != 0 || len(access.Users) != 0 {
		t.Fatalf("默认项目泄露成员目录: %+v %v", access, err)
	}
	if err := s.UpdateProject(t.Context(), member, fallback.ID, "不允许修改", "", true); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("普通成员修改默认: %v", err)
	}
	if _, err := s.ProjectAuthorization(t.Context(), member, fallback.ID); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("普通成员管理授权: %v", err)
	}
	if err := s.AddProjectMember(t.Context(), admin, fallback.ID, member.ID); !errors.Is(err, ErrProjectDefaultMembership) {
		t.Fatalf("手工默认成员: %v", err)
	}
	localManager, err := s.CreateUser(t.Context(), "fallback_local_manager", "合成本部门管理员", "password", []string{role.Role.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateProject(t.Context(), localManager, fallback.ID, "不允许同部门捷径", "", true); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("默认元数据部门绕过管理边界: %v", err)
	}
	if _, err := s.ProjectAuthorization(t.Context(), localManager, fallback.ID); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("默认元数据部门绕过授权边界: %v", err)
	}
	// 历史默认行保留，但无法绕过普通成员关系；停用普通项目也不能恢复兜底。
	legacy := model.ProjectMember{ProjectID: fallback.ID, UserID: member.ID, CreatedAt: time.Now().UTC()}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	ordinary, err := s.CreateProject(t.Context(), admin, "合成普通项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddProjectMember(t.Context(), admin, ordinary.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(ordinary).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveProject(t.Context(), member, fallback.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("旧默认成员绕过: %v", err)
	}
	// 不依赖 Casbin 重载：直接修改持久关系后，已缓存的 allow 也立即失效。
	if err := s.reloadPolicy("test_stale"); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("project_id = ? AND user_id = ?", ordinary.ID, member.ID).Delete(&model.ProjectMember{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.reloadPolicy("test_fallback_again"); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ProjectMember{ProjectID: ordinary.ID, UserID: member.ID}).Error; err != nil {
		t.Fatal(err)
	}
	allowed, err = s.HasPermission(ctx, member, "application.read")
	if err != nil || allowed {
		t.Fatalf("旧策略未立即失效: %v %v", allowed, err)
	}
	if _, err := FreshProjectPermissions(db, ctx, member.ID, fallback.ID); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("实时成员拒绝: %v", err)
	}
	ids, err := s.UserProjectIDs(t.Context(), member.ID)
	if err != nil || !slices.Equal(ids, []string{ordinary.ID}) {
		t.Fatalf("用户编辑固化默认: %v %v", ids, err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return s.replaceUserProjects(tx, member, nil) }); err != nil {
		t.Fatal(err)
	}
	var preserved model.ProjectMember
	if err := db.First(&preserved, "id = ?", legacy.RowID).Error; err != nil {
		t.Fatalf("保存普通项目清掉历史默认: %v", err)
	}
}

func TestGlobalDefaultIndependentSnapshotAndDeny(t *testing.T) {
	f := independentFixture(t)
	var fallback model.Project
	if err := f.db.First(&fallback, "uuid = ?", database.GlobalDefaultProjectID()).Error; err != nil {
		t.Fatal(err)
	}
	// 初始为普通成员，预览不应包含此人。
	before, err := f.service.ProjectAuthorization(t.Context(), f.admin, fallback.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Transaction(func(tx *gorm.DB) error { return f.service.replaceUserProjects(tx, f.member, nil) }); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.SetProjectAuthorization(t.Context(), f.admin, fallback.ID, ProjectAuthorizationInput{Revision: before.Revision, Members: before.Members})
	if !errors.Is(err, ErrProjectAuthorizationConflict) {
		t.Fatalf("动态成员变化未冲突: %v", err)
	}
	f.save(t, &fallback, f.reader.Role.ID)
	ctx := projectContext(context.Background(), f.member, &fallback)
	fresh, err := FreshProjectPermissions(f.db, ctx, f.member.ID, fallback.ID)
	if err != nil || !fresh.Permissions["application.read"] || fresh.Permissions["application.update"] {
		t.Fatalf("独立权限回落到全局: %+v %v", fresh, err)
	}
	if err := f.db.Create(&model.UserPermission{UserID: f.member.ID, Permission: "application.read", Effect: model.PermissionDeny}).Error; err != nil {
		t.Fatal(err)
	}
	fresh, err = FreshProjectPermissions(f.db, ctx, f.member.ID, fallback.ID)
	if err != nil || fresh.Permissions["application.read"] {
		t.Fatalf("全局拒绝失效: %+v %v", fresh, err)
	}
	newcomer, err := f.service.CreateUser(t.Context(), "fallback_newcomer", "合成新成员", "password", []string{f.writer.Role.ID})
	if err != nil {
		t.Fatal(err)
	}
	newcomerCtx := projectContext(context.Background(), newcomer, &fallback)
	fresh, err = FreshProjectPermissions(f.db, newcomerCtx, newcomer.ID, fallback.ID)
	if err != nil || len(fresh.Permissions) != 0 {
		t.Fatalf("新动态成员继承全局权限: %+v %v", fresh, err)
	}
	allowed, err := f.service.HasPermission(newcomerCtx, newcomer, "application.read")
	if err != nil || allowed {
		t.Fatalf("Casbin新成员独立隔离: %v %v", allowed, err)
	}
}
