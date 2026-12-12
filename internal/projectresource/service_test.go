package projectresource

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

type fixture struct {
	db      *gorm.DB
	service *Service
	access  *access.Service
	actor   model.User
	ctx     context.Context
	project string
	repo    model.GitRepository
	app     model.Application
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testutil.NewDatabase(t)
	testutil.CreateAdmin(t, db)
	permissions, err := access.NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	var actor model.User
	if err = db.First(&actor, "username = ?", "admin").Error; err != nil {
		t.Fatal(err)
	}
	project := database.DefaultProjectID(actor.DepartmentID)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: actor.ID, DepartmentID: actor.DepartmentID, ProjectID: project, AllDepartments: true})
	f := &fixture{db: db, service: New(db, permissions, nil), access: permissions, actor: actor, ctx: ctx, project: project}
	f.repo = model.GitRepository{ID: uuid.NewString(), Name: "原项目仓库", ProjectID: project, DepartmentID: actor.DepartmentID}
	f.app = model.Application{ID: uuid.NewString(), Name: "project_resource_app", RepositoryID: f.repo.ID, ProjectID: project, DepartmentID: actor.DepartmentID}
	for _, row := range []any{&f.repo, &f.app} {
		if err = db.WithContext(ctx).Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return f
}
func (f *fixture) read(t *testing.T, kind string, removed bool) Catalog {
	t.Helper()
	result, err := f.service.List(f.ctx, f.project, &f.actor, Query{Kind: kind, IncludeRemoved: removed})
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func auditOK(*gorm.DB, Change) error { return nil }
func (f *fixture) set(t *testing.T, item Item, associated bool) Item {
	t.Helper()
	result, _, err := f.service.SetAssociation(f.ctx, f.project, item.Kind, item.ID, &f.actor, Input{Associated: associated, Revision: item.Revision, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestDefaultProjectResourceAssociationPreservesDataAndReferences(t *testing.T) {
	f := newFixture(t)
	workflow := model.ReleaseWorkflow{ID: uuid.NewString(), Name: "原流水线", ApplicationID: f.app.ID, ProjectID: f.project, DepartmentID: f.actor.DepartmentID}
	run := model.PipelineRun{ID: uuid.NewString(), ApplicationID: f.app.ID, WorkflowID: workflow.ID, ProjectID: f.project, DepartmentID: f.actor.DepartmentID, Status: model.PipelineRunRunning}
	for _, row := range []any{&workflow, &run} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	initial := f.read(t, "application", false)
	if initial.Total != 1 || initial.Resources[0].Association != "owned" || !initial.Resources[0].CanChange {
		t.Fatalf("原项目资源目录无效: %+v", initial)
	}
	original := initial.Resources[0]
	removed := f.set(t, original, false)
	if removed.Association != "removed" || removed.Revision == original.Revision {
		t.Fatalf("移除没有新版本: %+v", removed)
	}
	if visible := f.read(t, "application", false); visible.Total != 0 {
		t.Fatalf("移除仍在已关联目录: %+v", visible)
	}
	if removedRows := f.read(t, "application", true); removedRows.Total != 1 || removedRows.Resources[0].Association != "removed" {
		t.Fatalf("已移除入口不能恢复: %+v", removedRows)
	}
	if associated, err := f.service.IsAssociated(f.ctx, f.project, "application", f.app.ID); err != nil || associated {
		t.Fatalf("准确入口仍关联: %v %v", associated, err)
	}
	var stored model.Application
	if err := f.db.First(&stored, "uuid = ?", f.app.ID).Error; err != nil || stored.ProjectID != f.project || stored.RepositoryID != f.repo.ID {
		t.Fatalf("移除改变应用或引用: %+v %v", stored, err)
	}
	var storedRun model.PipelineRun
	if err := f.db.First(&storedRun, "uuid = ?", run.ID).Error; err != nil || storedRun.Status != model.PipelineRunRunning || storedRun.ProjectID != f.project {
		t.Fatalf("移除改变运行: %+v %v", storedRun, err)
	}
	restored := f.set(t, removed, true)
	if restored.Association != "owned" || restored.Revision == original.Revision {
		t.Fatalf("恢复版本存在ABA: %+v", restored)
	}
	if _, _, err := f.service.SetAssociation(f.ctx, f.project, "application", f.app.ID, &f.actor, Input{Associated: false, Revision: original.Revision, Audit: auditOK}); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧确认在恢复后重新有效: %v", err)
	}
	if associated, err := f.service.IsAssociated(f.ctx, f.project, "application", f.app.ID); err != nil || !associated {
		t.Fatalf("恢复未生效: %v %v", associated, err)
	}
}

func TestProjectResourceAssociationAuditRollbackAndGrantRevocation(t *testing.T) {
	f := newFixture(t)
	item := f.read(t, "repository", false).Resources[0]
	auditFailure := errors.New("隔离审计失败")
	if _, _, err := f.service.SetAssociation(f.ctx, f.project, item.Kind, item.ID, &f.actor, Input{Associated: false, Revision: item.Revision, Audit: func(*gorm.DB, Change) error { return auditFailure }}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("审计失败未阻断: %v", err)
	}
	if associated, err := f.service.IsAssociated(f.ctx, f.project, item.Kind, item.ID); err != nil || !associated {
		t.Fatalf("失败事务仍移除资源: %v %v", associated, err)
	}
	for _, column := range []string{"is_superuser", "is_active"} {
		t.Run(column, func(t *testing.T) {
			f := newFixture(t)
			item := f.read(t, "repository", false).Resources[0]
			if err := f.db.Model(&model.User{}).Where("uuid = ?", f.actor.ID).Update(column, false).Error; err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.service.SetAssociation(f.ctx, f.project, item.Kind, item.ID, &f.actor, Input{Associated: false, Revision: item.Revision, Audit: auditOK}); !errors.Is(err, ErrForbidden) {
				t.Fatalf("旧超管身份仍有效: %v", err)
			}
			if _, err := f.service.List(f.ctx, f.project, &f.actor, Query{}); !errors.Is(err, ErrForbidden) {
				t.Fatalf("旧身份仍读目录: %v", err)
			}
		})
	}
}

func TestProjectResourceAssociationLocksCurrentDefaultBeforeAuthorization(t *testing.T) {
	f := newFixture(t)
	project := model.Project{ID: uuid.NewString(), Name: "切换目标", DepartmentID: f.actor.DepartmentID, IsActive: true}
	repo := model.GitRepository{ID: uuid.NewString(), Name: "切换目标仓库", ProjectID: project.ID, DepartmentID: project.DepartmentID}
	actor := model.User{ID: uuid.NewString(), Username: "resource_manager", DepartmentID: project.DepartmentID, IsActive: true}
	role := model.Role{ID: uuid.NewString(), Name: "resource_manager", DisplayName: "资源管理"}
	for _, row := range []any{&project, &repo, &actor, &role, &model.UserRole{UserID: actor.ID, RoleID: role.ID},
		&model.ProjectMember{ProjectID: project.ID, UserID: actor.ID},
		&model.RolePermission{RoleID: role.ID, Permission: PermissionRead}, &model.RolePermission{RoleID: role.ID, Permission: PermissionAssign}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	permissions, err := access.NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	service := New(f.db, permissions, nil)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: actor.ID, DepartmentID: actor.DepartmentID, ProjectID: project.ID})
	checkList := func(canChange bool) Item {
		t.Helper()
		list, err := service.List(ctx, project.ID, &actor, Query{Kind: "repository"})
		if err != nil || len(list.Resources) != 1 || list.Resources[0].ID != repo.ID || list.Resources[0].CanChange != canChange ||
			!slices.Contains(list.Permissions, PermissionRead) || slices.Contains(list.Permissions, PermissionAssign) != canChange {
			t.Fatalf("项目目录和行操作权限不同步：%+v %v", list, err)
		}
		return list.Resources[0]
	}
	item := checkList(true)
	setDefault := func(tx *gorm.DB) error {
		if err := tx.Model(&model.Project{}).Where("uuid = ?", f.project).UpdateColumn("is_default", false).Error; err != nil {
			return err
		}
		return tx.Model(&model.Project{}).Where("uuid = ?", project.ID).UpdateColumn("is_default", true).Error
	}
	// 在项目加锁读取前注入切换，覆盖旧实现先做授权、后加锁却不复核默认状态的窗口。
	const callback = "test:resource_switch_before_project_lock"
	locks := 0
	if err := f.db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if tx.Statement.Table == "projects" && ok && lock.Strength == "UPDATE" {
			locks++
			tx.AddError(setDefault(tx.Session(&gorm.Session{NewDB: true})))
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer f.db.Callback().Query().Remove(callback)
	_, _, err = service.SetAssociation(ctx, project.ID, item.Kind, item.ID, &actor, Input{Revision: item.Revision, Audit: auditOK})
	if !errors.Is(err, ErrForbidden) || locks != 1 {
		t.Fatalf("沿用了切换前的项目授权：locks=%d err=%v", locks, err)
	}
	// 注入的切换与失败写入一并回滚；实际切换后，列表和写入口均只允许读取。
	if err := f.db.Transaction(setDefault); err != nil {
		t.Fatal(err)
	}
	item = checkList(false)
	if _, _, err = service.SetAssociation(ctx, project.ID, item.Kind, item.ID, &actor, Input{Revision: item.Revision, Audit: auditOK}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("普通用户仍可修改全局默认项目资源：%v", err)
	}
}

func TestProjectResourceRemovalOnlyRevokesSelectedApplicationAssignment(t *testing.T) {
	f := newFixture(t)
	target, err := f.access.CreateProject(t.Context(), &f.actor, "分配项目", "", f.actor.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.access.CreateProject(t.Context(), &f.actor, "保留项目", "", f.actor.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	assignments := []model.ApplicationProjectAssignment{{ID: uuid.NewString(), ApplicationID: f.app.ID, TargetProjectID: target.ID, CreatedBy: f.actor.ID, CreatedAt: time.Now()}, {ID: uuid.NewString(), ApplicationID: f.app.ID, TargetProjectID: other.ID, CreatedBy: f.actor.ID, CreatedAt: time.Now()}}
	if err = f.db.Create(&assignments).Error; err != nil {
		t.Fatal(err)
	}
	result, err := f.service.List(f.ctx, target.ID, &f.actor, Query{Kind: "application"})
	if err != nil || result.Total != 1 || result.Resources[0].Association != "assigned" {
		t.Fatalf("分配资源未列出: %+v %v", result, err)
	}
	item := result.Resources[0]
	_, change, err := f.service.SetAssociation(f.ctx, target.ID, "application", f.app.ID, &f.actor, Input{Associated: false, Revision: item.Revision, Audit: auditOK})
	if err != nil || change.RemovedAssignmentID != assignments[0].ID {
		t.Fatalf("未撤销准确分配: %+v %v", change, err)
	}
	var current []model.ApplicationProjectAssignment
	if err = f.db.Find(&current, "application_id = ?", f.app.ID).Error; err != nil || len(current) != 1 || current[0].ID != assignments[1].ID {
		t.Fatalf("影响了其他项目授权: %+v %v", current, err)
	}
	var app model.Application
	if err = f.db.First(&app, "uuid = ?", f.app.ID).Error; err != nil || app.ProjectID != f.project || app.AssignmentRevision != 1 {
		t.Fatalf("原归属或CAS版本无效: %+v %v", app, err)
	}
	if owned := f.read(t, "application", false); owned.Total != 1 {
		t.Fatalf("取消分配移除原项目访问: %+v", owned)
	}
}

func TestProjectResourcesPaginationFilteringAndBatchQueries(t *testing.T) {
	f := newFixture(t)
	queries := 0
	count := func(*gorm.DB) { queries++ }
	if err := f.db.Callback().Query().Before("gorm:query").Register("test:project_resource_count", count); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Callback().Row().Before("gorm:row").Register("test:project_resource_count", count); err != nil {
		t.Fatal(err)
	}
	defer f.db.Callback().Query().Remove("test:project_resource_count")
	defer f.db.Callback().Row().Remove("test:project_resource_count")
	if _, err := f.service.List(f.ctx, f.project, &f.actor, Query{}); err != nil {
		t.Fatal(err)
	}
	before := queries
	for i := range 25 {
		row := model.BuildPlan{ID: uuid.NewString(), Name: []string{"api", "web"}[i%2] + uuid.NewString(), ProjectID: f.project, DepartmentID: f.actor.DepartmentID}
		if err := f.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	queries = 0
	if _, err := f.service.List(f.ctx, f.project, &f.actor, Query{}); err != nil {
		t.Fatal(err)
	}
	if queries != before {
		t.Fatalf("目录查询随资源数量增加: before=%d after=%d", before, queries)
	}
	result, err := f.service.List(f.ctx, f.project, &f.actor, Query{Kind: "build_plan", Search: "api", Page: 2, PageSize: 10})
	if err != nil || result.Total != 13 || len(result.Resources) != 3 || result.Page != 2 {
		t.Fatalf("分页筛选错误: %+v %v", result, err)
	}
	if !slices.Contains(result.Permissions, PermissionRead) || !slices.Contains(result.Permissions, PermissionAssign) {
		t.Fatalf("权限元数据缺失: %+v", result.Permissions)
	}
	for _, item := range result.Resources {
		if item.Kind != "build_plan" {
			t.Fatalf("混入其他种类: %+v", item)
		}
	}
	if _, err = f.service.List(f.ctx, f.project, &f.actor, Query{Kind: "arbitrary_table"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("接受任意资源类型: %v", err)
	}
}

func TestProjectResourceManagerCanRevokeOwnCrossDepartmentApplicationGrant(t *testing.T) {
	f := newFixture(t)
	department := model.Department{ID: uuid.NewString(), Name: "协作部门", IsActive: true}
	if err := f.db.Create(&department).Error; err != nil {
		t.Fatal(err)
	}
	target, err := f.access.CreateProject(t.Context(), &f.actor, "跨部门访问项目", "", department.ID)
	if err != nil {
		t.Fatal(err)
	}
	actor := model.User{ID: uuid.NewString(), Username: "resource_target_manager", DepartmentID: department.ID, IsActive: true}
	role := model.Role{ID: uuid.NewString(), Name: "project_resource_manager", DisplayName: "项目资源管理"}
	for _, row := range []any{&actor, &role, &model.UserRole{UserID: actor.ID, RoleID: role.ID}, &model.ProjectMember{ProjectID: target.ID, UserID: actor.ID}, &model.RolePermission{RoleID: role.ID, Permission: PermissionRead}, &model.RolePermission{RoleID: role.ID, Permission: PermissionAssign}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	assignment := model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: f.app.ID, TargetProjectID: target.ID, CreatedBy: f.actor.ID, CreatedAt: time.Now()}
	if err := f.db.Create(&assignment).Error; err != nil {
		t.Fatal(err)
	}
	permissions, err := access.NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	service := New(f.db, permissions, nil)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: actor.ID, DepartmentID: department.ID, ProjectID: target.ID})
	result, err := service.List(ctx, target.ID, &actor, Query{Kind: "application"})
	if err != nil || len(result.Resources) != 1 || !result.Resources[0].CanChange {
		t.Fatalf("目标项目资源权限未生效: %+v %v", result, err)
	}
	item := result.Resources[0]
	if _, _, err := service.SetAssociation(ctx, target.ID, item.Kind, item.ID, &actor, Input{Associated: false, Revision: item.Revision, Audit: auditOK}); err != nil {
		t.Fatalf("不能收回本项目已有分配: %v", err)
	}
	if _, err := service.List(ctx, f.project, &actor, Query{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("目标资源权限意外授予原项目: %v", err)
	}
	var app model.Application
	if err := f.db.First(&app, "uuid = ?", f.app.ID).Error; err != nil || app.ProjectID != f.project {
		t.Fatalf("撤销目标影响原项目: %+v %v", app, err)
	}
}
