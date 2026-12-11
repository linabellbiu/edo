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

type independentAuthorizationFixture struct {
	db                 *gorm.DB
	service            *Service
	admin, member      *model.User
	projectA, projectB *model.Project
	writer, reader     *RoleWithPermissions
}

func independentFixture(t *testing.T) independentAuthorizationFixture {
	t.Helper()
	db, s := newRolePolicySyncTestService(t, "independent_authorization")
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
	return independentAuthorizationFixture{db, s, admin, member, a, b, writer, reader}
}

func (f independentAuthorizationFixture) ctx(user *model.User, p *model.Project) context.Context {
	return database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: user.ID, DepartmentID: p.DepartmentID, ProjectID: p.ID, AllDepartments: user.IsSuperuser})
}

func (f independentAuthorizationFixture) save(t *testing.T, p *model.Project, roleID string) *ProjectAuthorizationView {
	t.Helper()
	view, err := f.service.ProjectAuthorization(t.Context(), f.admin, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	members := slices.Clone(view.Members)
	for i := range members {
		members[i].RoleIDs = []string{}
		members[i].Allow = []string{}
		members[i].Deny = []string{}
		if members[i].UserID == f.member.ID && roleID != "" {
			members[i].RoleIDs = []string{roleID}
		}
	}
	result, err := f.service.SetProjectAuthorization(t.Context(), f.admin, p.ID, ProjectAuthorizationInput{Revision: view.Revision, Members: members})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIndependentProjectAuthorizationSeparatesProjectsAndSources(t *testing.T) {
	f := independentFixture(t)
	inherited, err := f.service.ProjectAuthorization(t.Context(), f.admin, f.projectA.ID)
	if err != nil || inherited.Mode != "inherited" {
		t.Fatalf("继承预览失败: %+v %v", inherited, err)
	}
	var count int64
	f.db.Model(&model.ProjectAuthorization{}).Count(&count)
	if count != 0 {
		t.Fatal("读取预览写入了授权")
	}
	for _, role := range inherited.Roles {
		for _, code := range role.Permissions {
			if !ProjectPermission(code) {
				t.Fatal("预览泄露平台授权", code)
			}
		}
	}
	for _, permission := range inherited.Catalog {
		if !ProjectPermission(permission.Code) {
			t.Fatal("目录包含平台权限")
		}
	}
	f.save(t, f.projectA, f.writer.Role.ID)
	f.save(t, f.projectB, f.reader.Role.ID)
	for _, tc := range []struct {
		p     *model.Project
		write bool
	}{{f.projectA, true}, {f.projectB, false}} {
		ctx := f.ctx(f.member, tc.p)
		for _, code := range []string{"application.read", "application.update"} {
			want := code == "application.read" || tc.write
			allowed, err := f.service.HasPermission(ctx, f.member, code)
			if err != nil || allowed != want {
				t.Fatalf("Casbin项目隔离失败: project=%s code=%s allowed=%v err=%v", tc.p.Name, code, allowed, err)
			}
			fresh, err := FreshProjectPermissions(f.db, ctx, f.member.ID, tc.p.ID)
			if err != nil || fresh.Permissions[code] != want {
				t.Fatalf("实时项目隔离失败: %+v %v", fresh, err)
			}
			permissions, err := f.service.CurrentUserPermissions(ctx, f.member)
			if err != nil || slices.Contains(permissions, code) != want {
				t.Fatalf("身份项目权限错误: %v %v", permissions, err)
			}
		}
	}
	// 全局个人允许不能进入已独立的项目。
	if err := f.service.SetUserPermissions(t.Context(), f.member.ID, UserPermissionOverrides{Allow: []string{"application.update"}}); err != nil {
		t.Fatal(err)
	}
	allowed, err := f.service.HasPermission(f.ctx(f.member, f.projectB), f.member, "application.update")
	if err != nil || allowed {
		t.Fatalf("全局allow泄漏: %v %v", allowed, err)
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

func TestIndependentProjectAuthorizationPureProjectRoleAndFreshRevocation(t *testing.T) {
	f := independentFixture(t)
	f.save(t, f.projectA, f.reader.Role.ID)
	// 全局角色撤销后，纯项目绑定仍然出现在身份权限里。
	if err := f.service.SetUserRoles(t.Context(), f.member.ID, []string{}); err != nil {
		t.Fatal(err)
	}
	ctx := f.ctx(f.member, f.projectA)
	permissions, err := f.service.CurrentUserPermissions(ctx, f.member)
	if err != nil || !slices.Contains(permissions, "application.read") {
		t.Fatalf("纯项目角色未显示: %v %v", permissions, err)
	}
	stale, err := NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	f.save(t, f.projectA, "")
	cached, err := stale.HasCasbinPermission(ctx, f.member, "application.read")
	if err != nil || !cached {
		t.Fatal("未构造迟到策略", err)
	}
	allowed, err := stale.HasPermission(ctx, f.member, "application.read")
	if err != nil || allowed {
		t.Fatalf("缓存重新扩大撤销权限: %v %v", allowed, err)
	}
	fresh, err := FreshProjectPermissions(f.db, ctx, f.member.ID, f.projectA.ID)
	if err != nil || fresh.Permissions["application.read"] {
		t.Fatalf("后台撤权无效: %+v %v", fresh, err)
	}
	permissions, err = stale.CurrentUserPermissions(ctx, f.member)
	if err != nil || slices.Contains(permissions, "application.read") {
		t.Fatalf("身份返回旧权限: %v %v", permissions, err)
	}
	// 尚未同步的新 grant 不能靠 fresh 数据扩大缓存边界。
	f.save(t, f.projectA, f.reader.Role.ID)
	empty, err := NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	f.save(t, f.projectA, "")
	if err := empty.enforcer.LoadPolicy(); err != nil {
		t.Fatal(err)
	}
	f.save(t, f.projectA, f.reader.Role.ID)
	permissions, err = empty.CurrentUserPermissions(ctx, f.member)
	if err != nil || slices.Contains(permissions, "application.read") {
		t.Fatalf("未同步的新授权提前出现: %v %v", permissions, err)
	}
}

func TestIndependentProjectAuthorizationNewAndRejoinedMembersHaveNoGrants(t *testing.T) {
	f := independentFixture(t)
	f.save(t, f.projectA, f.writer.Role.ID)
	member, err := f.service.CreateUser(t.Context(), "authorization_new", "新成员", "password", []string{f.writer.Role.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.AddProjectMember(t.Context(), f.admin, f.projectA.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	assertEmpty := func(user *model.User) {
		t.Helper()
		fresh, err := FreshProjectPermissions(f.db, f.ctx(user, f.projectA), user.ID, f.projectA.ID)
		if err != nil || len(fresh.Permissions) != 0 {
			t.Fatalf("新成员继承了权限: %+v %v", fresh, err)
		}
		allowed, err := f.service.HasPermission(f.ctx(user, f.projectA), user, "application.update")
		if err != nil || allowed {
			t.Fatal("新成员获得Casbin写权限", err)
		}
	}
	assertEmpty(member)
	if err := f.service.RemoveProjectMember(t.Context(), f.admin, f.projectA.ID, f.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.service.AddProjectMember(t.Context(), f.admin, f.projectA.ID, f.member.ID); err != nil {
		t.Fatal(err)
	}
	assertEmpty(f.member)
}

func TestProjectAuthorizationPreviewConflictsAndValidation(t *testing.T) {
	f := independentFixture(t)
	mutations := []struct {
		name   string
		mutate func() error
	}{
		{"角色规则", func() error {
			return f.db.Model(&model.RolePermission{}).Where("role_id = ? AND permission = ?", f.writer.Role.ID, "application.update").Delete(&model.RolePermission{}).Error
		}},
		{"全局例外", func() error {
			return f.db.Create(&model.UserPermission{UserID: f.member.ID, Permission: "application.read", Effect: model.PermissionDeny}).Error
		}},
		{"账号停用", func() error {
			return f.db.Model(&model.User{}).Where("uuid = ?", f.member.ID).Update("is_active", false).Error
		}},
		{"项目停用", func() error {
			return f.db.Model(&model.Project{}).Where("uuid = ?", f.projectA.ID).Update("is_active", false).Error
		}},
		{"成员名单", func() error {
			return f.db.Where("project_id = ? AND user_id = ?", f.projectA.ID, f.member.ID).Delete(&model.ProjectMember{}).Error
		}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			preview, err := f.service.ProjectAuthorization(t.Context(), f.admin, f.projectA.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.mutate(); err != nil {
				t.Fatal(err)
			}
			_, err = f.service.SetProjectAuthorization(t.Context(), f.admin, f.projectA.ID, ProjectAuthorizationInput{Revision: preview.Revision, Members: preview.Members})
			if !errors.Is(err, ErrProjectAuthorizationConflict) {
				t.Fatalf("旧预览没有冲突: %v", err)
			}
		})
	}
	// 独立夹具验证输入和操作者边界，避免前面变更影响测试前提。
	f = independentFixture(t)
	preview, err := f.service.ProjectAuthorization(t.Context(), f.admin, f.projectA.ID)
	if err != nil {
		t.Fatal(err)
	}
	invalid := []struct {
		name   string
		mutate func(*ProjectAuthorizationInput)
	}{
		{"平台权限", func(i *ProjectAuthorizationInput) { i.Members[0].Allow = []string{PermissionUserUpdate} }},
		{"未知角色", func(i *ProjectAuthorizationInput) { i.Members[0].RoleIDs = []string{uuid.NewString()} }},
		{"未知成员", func(i *ProjectAuthorizationInput) { i.Members[0].UserID = uuid.NewString() }},
		{"重复成员", func(i *ProjectAuthorizationInput) { i.Members = append(i.Members, i.Members[0]) }},
		{"重复角色", func(i *ProjectAuthorizationInput) {
			i.Members[0].RoleIDs = []string{f.reader.Role.ID, f.reader.Role.ID}
		}},
		{"互斥例外", func(i *ProjectAuthorizationInput) {
			i.Members[0].Allow = []string{"application.read"}
			i.Members[0].Deny = []string{"application.read"}
		}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			input := ProjectAuthorizationInput{Revision: preview.Revision, Members: slices.Clone(preview.Members)}
			tc.mutate(&input)
			_, err := f.service.SetProjectAuthorization(t.Context(), f.admin, f.projectA.ID, input)
			if !errors.Is(err, ErrProjectAuthorizationInvalid) {
				t.Fatalf("无效配置未拒绝: %v", err)
			}
		})
	}
	// 平台成员管理权限不会获得超出当前项目业务权限的转授权限。
	if err := f.service.SetUserRoles(t.Context(), f.member.ID, []string{}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SetUserPermissions(t.Context(), f.member.ID, UserPermissionOverrides{Allow: []string{"project.member.update", "application.read"}}); err != nil {
		t.Fatal(err)
	}
	memberPreview, err := f.service.ProjectAuthorization(t.Context(), f.member, f.projectA.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range memberPreview.Members {
		memberPreview.Members[i].RoleIDs = []string{f.writer.Role.ID}
		memberPreview.Members[i].Allow = []string{}
		memberPreview.Members[i].Deny = []string{}
	}
	_, err = f.service.SetProjectAuthorization(t.Context(), f.member, f.projectA.ID, ProjectAuthorizationInput{Revision: memberPreview.Revision, Members: memberPreview.Members})
	if !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("越权转授未拒绝: %v", err)
	}
	if err := f.service.SetUserPermissions(t.Context(), f.member.ID, UserPermissionOverrides{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ProjectAuthorization(t.Context(), f.member, f.projectA.ID); !errors.Is(err, ErrAccessDelegationDenied) {
		t.Fatalf("无管理权限读取了授权: %v", err)
	}
}

func TestProjectAuthorizationAuditAndWriteFailureAreAtomic(t *testing.T) {
	f := independentFixture(t)
	f.save(t, f.projectA, f.reader.Role.ID)
	before, err := f.service.ProjectAuthorization(t.Context(), f.admin, f.projectA.ID)
	if err != nil {
		t.Fatal(err)
	}
	var audits int64
	if err := f.db.Model(&model.AuditLog{}).Where("resource_id = ? AND action = ?", f.projectA.ID, "project.member.update").Count(&audits).Error; err != nil || audits != 1 {
		t.Fatalf("缺少同事务成功审计: %d %v", audits, err)
	}
	fail := errors.New("模拟审计存储故障")
	if err := f.db.Callback().Create().Before("gorm:create").Register("test:project_audit_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_logs" {
			tx.AddError(fail)
		}
	}); err != nil {
		t.Fatal(err)
	}
	for i := range before.Members {
		before.Members[i].RoleIDs = []string{}
		before.Members[i].Allow = []string{"application.update"}
	}
	_, err = f.service.SetProjectAuthorization(t.Context(), f.admin, f.projectA.ID, ProjectAuthorizationInput{Revision: before.Revision, Members: before.Members})
	f.db.Callback().Create().Remove("test:project_audit_failure")
	if !errors.Is(err, ErrProjectAuthorizationUnavailable) {
		t.Fatalf("审计失败未终止写入: %v", err)
	}
	after, err := f.service.ProjectAuthorization(t.Context(), f.admin, f.projectA.ID)
	if err != nil || after.Revision != before.Revision {
		t.Fatalf("事务失败改变了授权: %+v %v", after, err)
	}
	allowed, err := f.service.HasPermission(f.ctx(f.member, f.projectA), f.member, "application.update")
	if err != nil || allowed {
		t.Fatal("失败写入产生授权", err)
	}
	// 独立项目引用同样阻止删除角色。
	if err := f.service.SetUserRoles(t.Context(), f.member.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.service.DeleteRole(t.Context(), f.reader.Role.ID); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("项目引用角色被删除: %v", err)
	}
}

func TestIndependentProjectAuthorizationLifecycleKeepsHistory(t *testing.T) {
	f := independentFixture(t)
	f.save(t, f.projectA, f.reader.Role.ID)
	f.save(t, f.projectB, f.reader.Role.ID)
	// 用户访问配置从任意当前项目移除甲项目，也必须只清理甲项目的授权。
	if err := f.db.WithContext(f.ctx(f.member, f.projectB)).Transaction(func(tx *gorm.DB) error { return f.service.replaceUserProjects(tx, f.member, []string{f.projectB.ID}) }); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := f.db.Table("project_member_roles").Where("project_id = ? AND user_id = ?", f.projectA.ID, f.member.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("用户访问配置移除项目遗留授权: %d %v", count, err)
	}
	if err := f.db.Table("project_member_roles").Where("project_id = ? AND user_id = ?", f.projectB.ID, f.member.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("移除甲项目误删乙项目授权: %d %v", count, err)
	}
	if err := f.service.DeleteUser(f.ctx(f.admin, f.projectA), f.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Table("project_member_roles").Where("user_id = ?", f.member.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("删除用户遗留跨项目授权: %d %v", count, err)
	}
	if err := f.service.DeleteProject(t.Context(), f.admin, f.projectA.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Table("project_authorizations").Where("project_id = ?", f.projectA.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("删除项目遗留模式记录: %d %v", count, err)
	}
	if err := f.db.Table("audit_logs").Where("resource_id = ? AND action = ?", f.projectA.ID, "project.member.update").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("删除项目误删成功审计: %d %v", count, err)
	}
}

func TestProjectAuthorizationConcurrentConfirmationsDoNotOverwrite(t *testing.T) {
	f := independentFixture(t)
	preview, err := f.service.ProjectAuthorization(t.Context(), f.admin, f.projectA.ID)
	if err != nil {
		t.Fatal(err)
	}
	input := ProjectAuthorizationInput{Revision: preview.Revision, Members: preview.Members}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := f.service.SetProjectAuthorization(context.Background(), f.admin, f.projectA.ID, input)
			results <- err
		}()
	}
	close(start)
	successes, conflicts := 0, 0
	for range 2 {
		err := <-results
		if err == nil {
			successes++
		} else if errors.Is(err, ErrProjectAuthorizationConflict) {
			conflicts++
		} else {
			t.Fatalf("并发确认出现非预期错误: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("同一预览并发覆盖授权: successes=%d conflicts=%d", successes, conflicts)
	}
	var audits int64
	if err := f.db.Model(&model.AuditLog{}).Where("resource_id = ? AND action = ?", f.projectA.ID, "project.member.update").Count(&audits).Error; err != nil || audits != 1 {
		t.Fatalf("并发确认成功审计不准确: %d %v", audits, err)
	}
}

func TestProjectPermissionSetsBatchRetainsEachProjectsOverrides(t *testing.T) {
	f := independentFixture(t)
	f.save(t, f.projectA, f.reader.Role.ID)
	before := f.save(t, f.projectB, "")
	for i := range before.Members {
		if before.Members[i].UserID == f.member.ID {
			before.Members[i].Allow = []string{"application.update"}
			before.Members[i].Deny = []string{"application.read"}
		}
	}
	if _, err := f.service.SetProjectAuthorization(t.Context(), f.admin, f.projectB.ID, ProjectAuthorizationInput{Revision: before.Revision, Members: before.Members}); err != nil {
		t.Fatal(err)
	}
	sets, err := ProjectPermissionSetsFromDB(f.db.WithContext(f.ctx(f.member, f.projectA)), f.member.ID, []string{f.projectA.ID, f.projectB.ID, f.projectB.ID})
	if err != nil || len(sets) != 2 || !sets[f.projectA.ID]["application.read"] || sets[f.projectA.ID]["application.update"] || !sets[f.projectB.ID]["application.update"] || sets[f.projectB.ID]["application.read"] {
		t.Fatalf("批量项目读取丢失原项目例外或串用权限: %+v %v", sets, err)
	}
}
