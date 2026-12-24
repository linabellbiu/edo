package applicationassignment

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

type fixture struct {
	db       *gorm.DB
	service  *Service
	access   *access.Service
	admin    *model.User
	app      model.Application
	repo     model.GitRepository
	workflow model.ReleaseWorkflow
	run      model.PipelineRun
	artifact model.Artifact
	target   *model.Project
	ctx      context.Context
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newOwnerFixture(t, false)
}

func newOwnerFixture(t *testing.T, ordinaryOwner bool) *fixture {
	t.Helper()
	db := testutil.NewDatabase(t)
	testutil.CreateAdmin(t, db)
	permissions, err := access.NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	var admin model.User
	if err := db.First(&admin, "username = ?", "admin").Error; err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: db, access: permissions, admin: &admin}
	f.service = New(db, permissions, nil)
	source := database.DefaultProjectID(admin.DepartmentID)
	if ordinaryOwner {
		project, err := permissions.CreateProject(t.Context(), &admin, "应用所属项目", "", admin.DepartmentID)
		if err != nil {
			t.Fatal(err)
		}
		source = project.ID
	}
	f.ctx = database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: admin.ID, DepartmentID: admin.DepartmentID, ProjectID: source, AllDepartments: true})
	f.target, err = permissions.CreateProject(t.Context(), &admin, "应用访问目标", "", admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	f.repo = model.GitRepository{ID: uuid.NewString(), ProjectID: source, DepartmentID: admin.DepartmentID, Name: "分配仓库", IsActive: true}
	f.app = model.Application{ID: uuid.NewString(), ProjectID: source, DepartmentID: admin.DepartmentID, Name: "assigned_app", RepositoryID: f.repo.ID}
	f.workflow = model.ReleaseWorkflow{ID: uuid.NewString(), ProjectID: source, DepartmentID: admin.DepartmentID, ApplicationID: f.app.ID, Name: "分配流水线"}
	f.run = model.PipelineRun{ID: uuid.NewString(), ProjectID: source, DepartmentID: admin.DepartmentID, ApplicationID: f.app.ID, WorkflowID: f.workflow.ID, Status: model.PipelineRunRunning}
	f.artifact = model.Artifact{ID: uuid.NewString(), ProjectID: source, DepartmentID: admin.DepartmentID, ApplicationID: f.app.ID, PipelineRunID: f.run.ID, Name: "构建制品"}
	for _, value := range []any{&f.repo, &f.app, &f.workflow, &f.run, &f.artifact} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func auditOK(*gorm.DB, Change) error { return nil }

func (f *fixture) get(t *testing.T) Snapshot {
	t.Helper()
	value, err := f.service.Get(f.ctx, f.app.ID, f.admin)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestAssignmentsKeepOwnershipAndRunningResources(t *testing.T) {
	f := newFixture(t)
	department := model.Department{ID: uuid.NewString(), Name: "其他部门", IsActive: true}
	if err := f.db.Create(&department).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := f.access.CreateProject(t.Context(), f.admin, "其他部门项目", "", department.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := f.get(t)
	if before.Application.OwnerProject.ID != f.app.ProjectID || before.Application.OwnerProject.DepartmentName == "" || len(before.AssignedProjectIDs) != 0 {
		t.Fatalf("原项目应作为隐式归属显示：%+v", before)
	}
	audits := 0
	result, change, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID, foreign.ID}, Revision: before.Revision,
		Audit: func(tx *gorm.DB, change Change) error {
			audits++
			if change.OwnerProject.ID != f.app.ProjectID || len(change.AddedProjectIDs) != 2 || len(change.AfterProjectIDs) != 2 {
				t.Fatalf("审计缺少原项目和访问项目：%+v", change)
			}
			var count int64
			if err := tx.Model(&model.ApplicationProjectAssignment{}).Where("application_id = ?", f.app.ID).Count(&count).Error; err != nil || count != 2 {
				t.Fatalf("审计必须与关联处于同一事务：count=%d err=%v", count, err)
			}
			return nil
		}})
	if err != nil || audits != 1 || len(result.AssignedProjectIDs) != 2 || len(change.AffectedProjects) != 2 {
		t.Fatalf("分配多个项目失败：%+v %v", result, err)
	}
	for _, row := range []struct{ table, id string }{
		{"applications", f.app.ID}, {"git_repositories", f.repo.ID}, {"release_workflows", f.workflow.ID},
		{"pipeline_runs", f.run.ID}, {"artifacts", f.artifact.ID},
	} {
		var owner struct{ ProjectID, DepartmentID string }
		if err := f.db.Table(row.table).Select("project_id", "department_id").Where("uuid = ?", row.id).Take(&owner).Error; err != nil || owner.ProjectID != f.app.ProjectID || owner.DepartmentID != f.app.DepartmentID {
			t.Fatalf("分配不能迁移应用或构建资源：table=%s owner=%+v err=%v", row.table, owner, err)
		}
	}
	var storedApplication model.Application
	if err := f.db.First(&storedApplication, "uuid = ?", f.app.ID).Error; err != nil || !storedApplication.UpdatedAt.Equal(f.app.UpdatedAt) {
		t.Fatalf("分配不能改写应用配置更新时间：before=%v after=%v err=%v", f.app.UpdatedAt, storedApplication.UpdatedAt, err)
	}
	var run model.PipelineRun
	if err := f.db.First(&run, "uuid = ?", f.run.ID).Error; err != nil || run.Status != model.PipelineRunRunning {
		t.Fatalf("分配不能停止或重建现有运行：%+v %v", run, err)
	}
	var first model.ApplicationProjectAssignment
	if err := f.db.First(&first, "application_id = ? AND target_project_id = ?", f.app.ID, f.target.ID).Error; err != nil {
		t.Fatal(err)
	}
	removed, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{foreign.ID}, Revision: result.Revision, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID, foreign.ID}, Revision: removed.Revision, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	var replaced model.ApplicationProjectAssignment
	if err := f.db.First(&replaced, "application_id = ? AND target_project_id = ?", f.app.ID, f.target.ID).Error; err != nil || replaced.ID == first.ID {
		t.Fatalf("重新分配不能恢复旧关联身份：old=%s new=%s err=%v", first.ID, replaced.ID, err)
	}
}

func TestAssignmentsRequireFreshOwnerAndTargetPermissions(t *testing.T) {
	f := newOwnerFixture(t, true)
	role, err := f.access.CreateRole(t.Context(), access.RoleInput{Name: "assigner", DisplayName: "应用分配员", Permissions: []string{access.PermissionApplicationAssign}})
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.access.CreateUser(t.Context(), "assignment-user", "分配用户", "correct horse battery staple", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.app.ProjectID, f.target.ID} {
		if err := grantProjectRole(t.Context(), f.access, f.admin, id, user.ID, role.ID); err != nil {
			t.Fatal(err)
		}
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: f.app.ProjectID})
	before, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil {
		t.Fatal(err)
	}
	assigned, _, err := f.service.Set(ctx, f.app.ID, user, Input{ProjectIDs: []string{f.target.ID}, Revision: before.Revision, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟其他实例已撤销目标项目的访问范围，本实例策略仍保留旧结果。
	if err := f.db.Where("project_id = ? AND user_id = ?", f.target.ID, user.ID).Delete(&model.ProjectMember{}).Error; err != nil {
		t.Fatal(err)
	}
	after, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil || len(after.AssignedProjectIDs) != 1 {
		t.Fatalf("失去目标资格不能静默丢失已有分配：%+v %v", after, err)
	}
	index := slices.IndexFunc(after.Projects, func(p Project) bool { return p.ID == f.target.ID })
	if index < 0 || after.Projects[index].Assignable {
		t.Fatalf("旧目标应保留但不可新增：%+v", after.Projects)
	}
	cleared, _, err := f.service.Set(ctx, f.app.ID, user, Input{ProjectIDs: []string{}, Revision: assigned.Revision, Audit: auditOK})
	if err != nil || len(cleared.AssignedProjectIDs) != 0 {
		t.Fatalf("仍有原项目分配权时必须可撤销旧目标：%+v %v", cleared, err)
	}
	if _, _, err := f.service.Set(ctx, f.app.ID, user, Input{ProjectIDs: []string{f.target.ID}, Revision: cleared.Revision, Audit: auditOK}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("不能重新授予无目标权限的分配：%v", err)
	}
	// 原项目撤权：移除成员访问范围，角色即使不再包含分配权限也不能继续管理。
	if err := f.db.Where("project_id = ? AND user_id = ?", f.app.ProjectID, user.ID).Delete(&model.ProjectMember{}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Get(ctx, f.app.ID, user); !errors.Is(err, ErrForbidden) {
		t.Fatalf("原项目撤权后不能管理分配：%v", err)
	}
	foreignContext := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: user.ID, DepartmentID: f.target.DepartmentID, ProjectID: f.target.ID})
	if _, err := f.service.Get(foreignContext, f.app.ID, user); !errors.Is(err, ErrNotFound) {
		t.Fatalf("普通用户只能从真实原项目管理应用分配：%v", err)
	}
}

func TestSuperuserManagesAssignmentsOnlyFromOwnerProject(t *testing.T) {
	f := newFixture(t)
	department := model.Department{ID: uuid.NewString(), Name: "跨部门访问", IsActive: true}
	if err := f.db.Create(&department).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := f.access.CreateProject(t.Context(), f.admin, "跨部门访问项目", "", department.ID)
	if err != nil {
		t.Fatal(err)
	}
	other := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.admin.ID, ProjectID: foreign.ID, DepartmentID: department.ID, AllDepartments: true})
	if _, err := f.service.Get(other, f.app.ID, f.admin); !errors.Is(err, ErrNotFound) {
		t.Fatalf("其他项目不能读取分配：%v", err)
	}
	ctx := f.ctx
	before, err := f.service.Get(ctx, f.app.ID, f.admin)
	if err != nil || before.Application.OwnerProject.ID != f.app.ProjectID {
		t.Fatalf("超管在所属项目应能读取准确应用分配：%+v %v", before, err)
	}
	audits := 0
	assigned, change, err := f.service.Set(ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{foreign.ID, f.target.ID}, Revision: before.Revision,
		Audit: func(tx *gorm.DB, change Change) error {
			audits++
			scope, _ := database.DepartmentScopeFromContext(tx.Statement.Context)
			if scope.ProjectID != f.app.ProjectID || scope.DepartmentID != f.app.DepartmentID || change.OwnerProject.ID != f.app.ProjectID {
				t.Fatalf("审计应保留实际访问项目和应用原归属：scope=%+v change=%+v", scope, change)
			}
			return nil
		}})
	if err != nil || audits != 1 || len(assigned.AssignedProjectIDs) != 2 || change.OwnerProject.ID != f.app.ProjectID || !slices.Contains(assigned.AssignedProjectIDs, foreign.ID) {
		t.Fatalf("超管应能保留或增加当前访问项目分配：%+v %+v %v", assigned, change, err)
	}
	if _, _, err := f.service.Set(other, f.app.ID, f.admin, Input{ProjectIDs: []string{}, Revision: assigned.Revision, Audit: auditOK}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("被分配的项目不能管理来源项目的分配：%v", err)
	}
	if _, _, err := f.service.Set(ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.app.ProjectID}, Revision: assigned.Revision, Audit: auditOK}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("原归属不能再次作为显式分配：%v", err)
	}
	if _, _, err := f.service.Set(ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{}, Revision: before.Revision, Audit: auditOK}); !errors.Is(err, ErrConflict) {
		t.Fatalf("超管跨项目操作仍须检查分配版本：%v", err)
	}
	cleared, _, err := f.service.Set(ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{}, Revision: assigned.Revision, Audit: auditOK})
	if err != nil || len(cleared.AssignedProjectIDs) != 0 {
		t.Fatalf("超管应能从当前项目撤销分配：%+v %v", cleared, err)
	}
	var stored model.Application
	if err := f.db.First(&stored, "uuid = ?", f.app.ID).Error; err != nil || stored.ProjectID != f.app.ProjectID || stored.DepartmentID != f.app.DepartmentID {
		t.Fatalf("超管操作不能迁移应用归属：%+v %v", stored, err)
	}
}

func TestSuperuserAssignmentRechecksDatabaseIdentity(t *testing.T) {
	for _, mutation := range []struct {
		name   string
		values map[string]any
	}{
		{"撤销超管", map[string]any{"is_superuser": false}},
		{"停用账户", map[string]any{"is_active": false}},
		{"身份版本变化", map[string]any{"auth_version": gorm.Expr("auth_version + 1")}},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := f.ctx
			before, err := f.service.Get(ctx, f.app.ID, f.admin)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.db.Model(&model.User{}).Where("uuid = ?", f.admin.ID).Updates(mutation.values).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.Get(ctx, f.app.ID, f.admin); !errors.Is(err, ErrForbidden) {
				t.Fatalf("旧超管身份不能继续读取分配：%v", err)
			}
			if _, _, err := f.service.Set(ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID}, Revision: before.Revision, Audit: func(*gorm.DB, Change) error {
				t.Fatal("旧超管身份不能进入审计提交")
				return nil
			}}); !errors.Is(err, ErrForbidden) {
				t.Fatalf("旧超管身份不能继续修改分配：%v", err)
			}
			var count int64
			if err := f.db.Model(&model.ApplicationProjectAssignment{}).Where("application_id = ?", f.app.ID).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("失效身份不能留下分配写入：%d %v", count, err)
			}
		})
	}
}

func TestAssignmentsRejectStaleRevisionAndRollBackAudit(t *testing.T) {
	f := newFixture(t)
	before := f.get(t)
	failedAudit := errors.New("内部审计故障")
	if _, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID}, Revision: before.Revision, Audit: func(*gorm.DB, Change) error { return failedAudit }}); !errors.Is(err, failedAudit) {
		t.Fatalf("审计失败不能提交：%v", err)
	}
	rolledBack := f.get(t)
	if rolledBack.Revision != before.Revision || len(rolledBack.AssignedProjectIDs) != 0 {
		t.Fatalf("审计失败未原子回滚：%+v", rolledBack)
	}
	assigned, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID}, Revision: before.Revision, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{}, Revision: before.Revision, Audit: auditOK}); !errors.Is(err, ErrConflict) {
		t.Fatalf("并发旧快照不能覆盖已分配内容：%v", err)
	}
	cleared, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{}, Revision: assigned.Revision, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Revision == before.Revision {
		t.Fatal("授予再撤销不能恢复过期的空分配版本")
	}
	if _, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID}, Revision: before.Revision, Audit: auditOK}); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧空快照不能在撤销后重新授予：%v", err)
	}
}

func TestAssignmentRelationHasUniqueTargetAndCanonicalIdentity(t *testing.T) {
	f := newFixture(t)
	first := model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: f.app.ID, TargetProjectID: f.target.ID, CreatedBy: f.admin.ID, CreatedAt: time.Now().UTC()}
	if err := f.db.WithContext(f.ctx).Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	if first.TargetProjectID != f.target.ID {
		t.Fatal("创建范围回调不能把目标改成原项目")
	}
	duplicate := first
	duplicate.RowID, duplicate.ID = 0, uuid.NewString()
	if err := f.db.Create(&duplicate).Error; !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("应用与目标项目必须具有唯一关联：%v", err)
	}
	if err := database.Migrate(t.Context(), f.db); err != nil {
		t.Fatalf("重复迁移应保持关联数据：%v", err)
	}
	var count int64
	if err := f.db.Model(&model.ApplicationProjectAssignment{}).Where("application_id = ?", f.app.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("迁移改变已有分配：%d %v", count, err)
	}
}

func TestAssignmentsConcurrentWritersDoNotOverwriteEachOther(t *testing.T) {
	f := newFixture(t)
	otherProject, err := f.access.CreateProject(t.Context(), f.admin, "另一分配目标", "", f.admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	before := f.get(t)
	otherDB := testutil.ReopenDatabase(t, f.db)
	otherService := New(otherDB, f.access, nil)
	firstInside, secondAttempted := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	var releaseOnce, attemptOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	if err := otherDB.Callback().Update().Before("gorm:update").Register("test:assignment-second-lock", func(tx *gorm.DB) {
		if tx.Statement.Table == "applications" {
			attemptOnce.Do(func() { close(secondAttempted) })
		}
	}); err != nil {
		t.Fatal(err)
	}
	firstResult, secondResult := make(chan error, 1), make(chan error, 1)
	go func() {
		_, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID}, Revision: before.Revision, Audit: func(*gorm.DB, Change) error {
			close(firstInside)
			<-release
			return nil
		}})
		firstResult <- err
	}()
	select {
	case <-firstInside:
	case err := <-firstResult:
		t.Fatalf("首个修改未进入事务：%v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("首个修改未进入事务")
	}
	go func() {
		_, _, err := otherService.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{otherProject.ID}, Revision: before.Revision, Audit: auditOK})
		secondResult <- err
	}()
	select {
	case <-secondAttempted:
	case <-time.After(5 * time.Second):
		t.Fatal("第二个修改未竞争应用锁")
	}
	unblock()
	if err := <-firstResult; err != nil {
		t.Fatalf("首个已授权修改失败：%v", err)
	}
	if err := <-secondResult; !errors.Is(err, ErrConflict) {
		t.Fatalf("等待行锁的旧版本应冲突，不能覆盖首个修改：%v", err)
	}
	after := f.get(t)
	if len(after.AssignedProjectIDs) != 1 || after.AssignedProjectIDs[0] != f.target.ID {
		t.Fatalf("并发写覆盖了已提交分配：%+v", after.AssignedProjectIDs)
	}
}

func TestAssignmentsRejectUnavailableTargetsButAllowRevokingOrphanedGrant(t *testing.T) {
	for _, unavailable := range []string{"停用", "删除"} {
		t.Run(unavailable, func(t *testing.T) {
			f := newFixture(t)
			before := f.get(t)
			assigned, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID}, Revision: before.Revision, Audit: auditOK})
			if err != nil {
				t.Fatal(err)
			}
			if unavailable == "停用" {
				err = f.db.Model(&model.Project{}).Where("uuid = ?", f.target.ID).Update("is_active", false).Error
			} else {
				err = f.db.Delete(&model.Project{}, "uuid = ?", f.target.ID).Error
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{f.target.ID}, Revision: assigned.Revision, Audit: auditOK}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("目标不可用时不得提交保留分配: %v", err)
			}
			removed, _, err := f.service.Set(f.ctx, f.app.ID, f.admin, Input{ProjectIDs: []string{}, Revision: assigned.Revision, Audit: auditOK})
			if err != nil || len(removed.AssignedProjectIDs) != 0 {
				t.Fatalf("原项目仍应能撤销不可用目标: %+v %v", removed, err)
			}
		})
	}
}
