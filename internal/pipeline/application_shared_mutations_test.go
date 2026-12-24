package pipeline

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
)

func TestAssignedApplicationCannotWriteSourceProjectEvenWithActionPermissions(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	actor, _ := database.DepartmentScopeFromContext(f.shared)
	metadata := ApplicationInput{Name: f.app.Name, Description: "目标项目更新说明", RepositoryID: f.app.RepositoryID}
	if _, err := f.service.UpdateApplication(f.shared, f.app.ID, metadata); !errors.Is(err, cicd.ErrExecutionAuthorization) {
		t.Fatalf("只读权限不能修改共享应用: %v", err)
	}
	if _, err := f.service.CreateApplicationWorkflow(f.shared, f.app.ID, actor.UserID, WorkflowCreateInput{Name: "新的流水线"}); !errors.Is(err, cicd.ErrExecutionAuthorization) {
		t.Fatalf("只读权限不能新建共享流水线: %v", err)
	}
	for _, permission := range []string{"application.update", "workflow.create", "workflow.update", "workflow.delete"} {
		f.put(t, &model.RolePermission{RoleID: f.role, Permission: permission})
	}
	foreignRepository := model.GitRepository{ID: uuid.NewString(), Name: "原项目另一仓库", IsActive: true}
	f.put(t, &foreignRepository)
	foreign := metadata
	foreign.RepositoryID = foreignRepository.ID
	if _, err := f.service.UpdateApplication(f.shared, f.app.ID, foreign); !errors.Is(err, cicd.ErrExecutionAuthorization) {
		t.Fatalf("修改权限不能替换原仓库: %v", err)
	}
	if _, err := f.service.UpdateApplication(f.shared, f.app.ID, metadata); !errors.Is(err, cicd.ErrExecutionAuthorization) {
		t.Fatalf("分配不能授权修改来源应用: %v", err)
	}
	if err := f.service.SetApplicationActive(f.shared, f.app.ID, false); !errors.Is(err, cicd.ErrExecutionAuthorization) {
		t.Fatalf("分配不能授权停用来源应用: %v", err)
	}
	if _, err := f.service.CreateApplicationWorkflow(f.shared, f.app.ID, actor.UserID, WorkflowCreateInput{Name: "新的流水线"}); !errors.Is(err, cicd.ErrExecutionAuthorization) {
		t.Fatalf("分配不能授权创建来源项目流水线: %v", err)
	}
	owner, _ := database.DepartmentScopeFromContext(f.owner)
	changed, err := f.service.UpdateApplication(f.owner, f.app.ID, metadata)
	if err != nil || changed.Description != metadata.Description || changed.ProjectID != f.app.ProjectID || changed.RepositoryID != f.app.RepositoryID {
		t.Fatalf("所属项目应能修改应用的普通字段: %+v err=%v", changed, err)
	}
	if err := f.service.SetApplicationActive(f.owner, f.app.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SetApplicationActive(f.owner, f.app.ID, true); err != nil {
		t.Fatal(err)
	}
	created, err := f.service.CreateApplicationWorkflow(f.owner, f.app.ID, owner.UserID, WorkflowCreateInput{Name: "新的流水线"})
	if err != nil || created.Workflow.ProjectID != f.app.ProjectID || created.Workflow.CreatedBy != owner.UserID {
		t.Fatalf("创建流水线应记录真实操作者和原项目: %+v err=%v", created, err)
	}
	trigger := model.WorkflowNode{ID: "source", Name: "源码", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Events: []string{"manual"}, Branch: "main"}}
	edited, err := f.service.SaveApplicationWorkflow(f.owner, f.app.ID, created.Workflow.ID, owner.UserID, WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: "新的流水线说明", Revision: created.Workflow.Revision, Source: trigger,
		Stages: []model.WorkflowStage{{ID: "test", Name: "检查", Tasks: []model.WorkflowNode{parallelShell("lint")}}},
	})
	if err != nil || edited.Workflow.ProjectID != f.app.ProjectID || edited.Workflow.UpdatedBy != owner.UserID || edited.Workflow.Revision != created.Workflow.Revision+1 {
		t.Fatalf("保存流水线应记录真实操作者和原项目: %+v err=%v", edited, err)
	}
	if err := f.service.DeleteApplicationWorkflow(f.owner, f.app.ID, created.Workflow.ID); err != nil {
		t.Fatalf("所属项目未能删除指定流水线: %v", err)
	}
	if err := f.db.Delete(&f.assignment).Error; err != nil {
		t.Fatal(err)
	}
	f.put(t, &model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: f.app.ID, TargetProjectID: f.assignment.TargetProjectID})
	metadata.Description = "不得从旧分配写入"
	var originalApplication model.Application
	if err := f.db.First(&originalApplication, "uuid = ?", f.app.ID).Error; err != nil {
		t.Fatal(err)
	}
	staleSave := WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: "旧分配修改的流水线", Revision: f.workflow.Revision,
		Source: trigger,
	}
	attempts := []struct {
		name string
		run  func() error
	}{
		{"更新应用", func() error { _, err := f.service.UpdateApplication(f.shared, f.app.ID, metadata); return err }},
		{"停用应用", func() error { return f.service.SetApplicationActive(f.shared, f.app.ID, false) }},
		{"创建流水线", func() error {
			_, err := f.service.CreateApplicationWorkflow(f.shared, f.app.ID, actor.UserID, WorkflowCreateInput{Name: "旧分配新增"})
			return err
		}},
		{"保存流水线", func() error {
			_, err := f.service.SaveApplicationWorkflow(f.shared, f.app.ID, f.workflow.ID, actor.UserID, staleSave)
			return err
		}},
		{"删除流水线", func() error { return f.service.DeleteApplicationWorkflow(f.shared, f.app.ID, f.workflow.ID) }},
	}
	for _, attempt := range attempts {
		if err := attempt.run(); !errors.Is(err, cicd.ErrExecutionAuthorization) && !errors.Is(err, access.ErrAccessDelegationDenied) {
			t.Fatalf("重新分配后旧授权仍能%s: %v", attempt.name, err)
		}
	}
	var current model.Application
	if err := f.db.First(&current, "uuid = ?", f.app.ID).Error; err != nil || current.Description != originalApplication.Description || !current.IsActive ||
		current.UpdatedAt != originalApplication.UpdatedAt || current.RepositoryID != f.app.RepositoryID || current.ProjectID != f.app.ProjectID {
		t.Fatalf("旧分配写入改变了应用: %v", err)
	}
	var latest model.ReleaseWorkflow
	if err := f.db.First(&latest, "uuid = ?", f.workflow.ID).Error; err != nil || latest.Revision != f.workflow.Revision || latest.Name != f.workflow.Name {
		t.Fatalf("旧分配写入改变了流水线: %v", err)
	}
	var workflows int64
	if err := f.db.Model(&model.ReleaseWorkflow{}).Where("application_id = ?", f.app.ID).Count(&workflows).Error; err != nil || workflows != 1 {
		t.Fatalf("旧分配写入增加了流水线: count=%d err=%v", workflows, err)
	}
}

func TestSharedApplicationUpdateCannotRestoreStaleRepositoryAfterLock(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	f.put(t, &model.RolePermission{RoleID: f.role, Permission: "application.update"})
	newRepository := model.GitRepository{ID: uuid.NewString(), Name: "所属项目更新后的仓库", IsActive: true}
	f.put(t, &newRepository)
	const callback = "test:replace_owner_application_repository_at_lock"
	var changed atomic.Bool
	if err := f.db.Callback().Update().After("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "applications" || changed.Swap(true) {
			return
		}
		// 在锁后的读点模拟应用当前仓库与入请求时的原仓库不同。
		if err := tx.Session(&gorm.Session{NewDB: true}).Model(&model.Application{}).Where("uuid = ?", f.app.ID).
			UpdateColumn("repository_id", newRepository.ID).Error; err != nil {
			tx.AddError(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Update().Remove(callback) })
	_, err := f.service.UpdateApplication(f.shared, f.app.ID, ApplicationInput{
		Name: f.app.Name, RepositoryID: f.app.RepositoryID, Description: "不得覆盖原项目的更新",
	})
	if !changed.Load() || !errors.Is(err, cicd.ErrExecutionAuthorization) {
		t.Fatalf("锁后的应用仓库身份变化未阻止提交: changed=%v err=%v", changed.Load(), err)
	}
	var current model.Application
	if err := f.db.First(&current, "uuid = ?", f.app.ID).Error; err != nil || current.Description != f.app.Description {
		t.Fatalf("被拒绝的共享更新仍修改了应用: %v", err)
	}
}

func TestWorkflowSaveRechecksCurrentProjectReferencesInsideApplicationLock(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	member := projectReferenceOrdinaryOwner(t, f)
	actor, _ := database.DepartmentScopeFromContext(member)
	plan := model.BuildPlan{
		ID: uuid.NewString(), Name: "原关联的构建方案", Kind: model.BuildPlanScript, Script: "printf result > result.txt",
		ArtifactPath: "result.txt", WorkingDirectory: ".", RuntimeImage: model.DefaultRuntimeImage, TimeoutSeconds: 30, IsActive: true,
	}
	trigger := model.WorkflowNode{ID: "source", Name: "源码", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Events: []string{"manual"}, Branch: "main"}}
	stages := []model.WorkflowStage{{ID: "build-stage", Name: "构建", Tasks: []model.WorkflowNode{{ID: "build", Name: "构建", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: plan.ID}}}}}
	referenceOwner := model.ReleaseWorkflow{
		ID: uuid.NewString(), Name: "保留方案引用的另一流水线", ApplicationID: f.app.ID, SchemaVersion: model.WorkflowSchemaVersion,
		Source: trigger, Stages: stages,
	}
	f.put(t, &plan, &referenceOwner)
	projectReferenceRemove(t, f, "build_plan", plan.ID)
	if err := f.service.validateWorkflowProjectResourceInputs(member, f.app.ID, trigger, stages); err != nil {
		t.Fatalf("锁前已关联的构建方案应通过普通验证: %v", err)
	}
	const callback = "test:remove_application_reference_after_lock"
	var changed atomic.Bool
	if err := f.db.Callback().Update().After("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "applications" || changed.Swap(true) {
			return
		}
		// 同一个事务内模拟请求预校验后，锁下读到最后一处引用已移除。
		if err := tx.Session(&gorm.Session{NewDB: true}).Delete(&model.ReleaseWorkflow{}, "uuid = ?", referenceOwner.ID).Error; err != nil {
			tx.AddError(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Update().Remove(callback) })
	_, err := f.service.SaveApplicationWorkflow(member, f.app.ID, f.workflow.ID, actor.UserID, WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: f.workflow.Name, Revision: f.workflow.Revision, Source: trigger, Stages: stages,
	})
	if !changed.Load() || !errors.Is(err, ErrApplicationProjectResourceRemoved) {
		t.Fatalf("锁前通过的关联移除后仍能保存: changed=%v err=%v", changed.Load(), err)
	}
	var saved model.ReleaseWorkflow
	if err := f.db.First(&saved, "uuid = ?", f.workflow.ID).Error; err != nil || saved.Revision != f.workflow.Revision || len(saved.Stages) != len(f.workflow.Stages) {
		t.Fatalf("锁下关联拒绝后仍写入了修改: %v", err)
	}
}
