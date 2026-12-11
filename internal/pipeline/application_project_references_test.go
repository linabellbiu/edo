package pipeline

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

func projectReferenceOrdinaryOwner(t *testing.T, f *applicationCatalogFixture) context.Context {
	t.Helper()
	shared, _ := database.DepartmentScopeFromContext(f.shared)
	// 夹具可能已经绑定同一角色与项目访问范围，重复写入按幂等处理。
	if err := f.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.UserRole{UserID: shared.UserID, RoleID: f.role}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.ProjectMember{ProjectID: f.app.ProjectID, UserID: shared.UserID}).Error; err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"workflow.update", "workflow.create", "application.update", "pipeline_run.execute"} {
		if err := f.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.RolePermission{RoleID: f.role, Permission: code}).Error; err != nil {
			t.Fatal(err)
		}
	}
	permissions, err := access.NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	f.service.ConfigureDeliveryAccess(permissions)
	f.put(t, &model.ApplicationRepository{ID: uuid.NewString(), ApplicationID: f.app.ID, RepositoryID: f.repoID})
	return database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: shared.UserID, ProjectID: f.app.ProjectID, DepartmentID: f.app.DepartmentID})
}
func projectReferencePlan(t *testing.T, f *applicationCatalogFixture, name string) model.BuildPlan {
	t.Helper()
	plan := model.BuildPlan{ID: uuid.NewString(), Name: name, Kind: model.BuildPlanScript, Script: "printf result > result.txt", WorkingDirectory: ".", ArtifactPath: "result.txt", RuntimeImage: model.DefaultRuntimeImage, TimeoutSeconds: 30, IsActive: true}
	f.put(t, &plan)
	return plan
}
func projectReferenceInput(f *applicationCatalogFixture, planID string, revision uint64) WorkflowInput {
	return WorkflowInput{SchemaVersion: model.WorkflowSchemaVersion, Name: f.workflow.Name, Revision: revision, SaveOnly: true,
		Source: model.WorkflowNode{ID: "source", Name: "源码", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Branch: "main", Events: []string{"manual"}}},
		Stages: []model.WorkflowStage{{ID: "build", Name: "构建", Tasks: []model.WorkflowNode{{ID: "task", Name: "脚本构建", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: planID}}}}}}
}
func projectReferenceRemove(t *testing.T, f *applicationCatalogFixture, kind, id string) model.ProjectResourceExclusion {
	t.Helper()
	row := model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: f.app.ProjectID, ResourceKind: kind, ResourceID: id, IsRemoved: true}
	if err := f.db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row
}
func projectReferenceSave(t *testing.T, f *applicationCatalogFixture, ctx context.Context, input WorkflowInput) *WorkflowResult {
	t.Helper()
	scope, _ := database.DepartmentScopeFromContext(ctx)
	result, err := f.service.SaveApplicationWorkflow(ctx, f.app.ID, f.workflow.ID, scope.UserID, input)
	if err != nil {
		t.Fatalf("保存流水线失败: %v", err)
	}
	return result
}

func TestApplicationProjectReferencesKeepExistingPlanAndRejectNewRemovedPlan(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx := projectReferenceOrdinaryOwner(t, f)
	scope, _ := database.DepartmentScopeFromContext(ctx)
	existing := projectReferencePlan(t, f, "已保存构建")
	candidate := projectReferencePlan(t, f, "新构建")
	var current model.ReleaseWorkflow
	if err := f.db.First(&current, "uuid = ?", f.workflow.ID).Error; err != nil {
		t.Fatal(err)
	}
	first := projectReferenceSave(t, f, ctx, projectReferenceInput(f, existing.ID, current.Revision))
	projectReferenceRemove(t, f, "build_plan", existing.ID)
	removedCandidate := projectReferenceRemove(t, f, "build_plan", candidate.ID)
	retained := projectReferenceSave(t, f, ctx, projectReferenceInput(f, existing.ID, first.Workflow.Revision))
	// 已保存引用的正常待选版本准备继续使用原方案，不因项目目录移除而改写配置。
	if err := f.db.Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.workflow.ID).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}
	if run, err := f.service.PrepareWorkflowRun(ctx, f.app.ID, f.workflow.ID, scope.UserID); err != nil || run == nil {
		t.Fatalf("已保存移除方案不能继续准备构建: %+v %v", run, err)
	}
	if _, err := f.service.SaveApplicationWorkflow(ctx, f.app.ID, f.workflow.ID, scope.UserID, projectReferenceInput(f, candidate.ID, retained.Workflow.Revision)); !errors.Is(err, ErrApplicationProjectResourceRemoved) {
		t.Fatalf("普通成员可新绑定已移除方案: %v", err)
	}
	if err := f.db.Model(&removedCandidate).Update("is_removed", false).Error; err != nil {
		t.Fatal(err)
	}
	restored := projectReferenceSave(t, f, ctx, projectReferenceInput(f, candidate.ID, retained.Workflow.Revision))
	if restored.Workflow.Stages[0].Tasks[0].Config.BuildPlanID != candidate.ID {
		t.Fatal("恢复后未保存原准确方案")
	}
}

func TestApplicationProjectReferencesAllowActiveSuperuserAndPreserveSharedRestriction(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	plan := projectReferencePlan(t, f, "超管可关联方案")
	projectReferenceRemove(t, f, "build_plan", plan.ID)
	if err := f.service.ValidateApplicationProjectResourceInputs(f.owner, f.app.ID, map[string][]string{"build_plan": {plan.ID}}); err != nil {
		t.Fatalf("有效超管被项目关联限制: %v", err)
	}
	if err := f.service.ValidateAssignedWorkflowResources(f.shared, f.app.ID, model.WorkflowNode{}, projectReferenceInput(f, plan.ID, 1).Stages); !errors.Is(err, ErrAssignedApplicationResource) {
		t.Fatalf("共享项目旧白名单被放宽: %v", err)
	}
}

func TestApplicationProjectReferencesRecheckAfterApplicationLock(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx := projectReferenceOrdinaryOwner(t, f)
	scope, _ := database.DepartmentScopeFromContext(ctx)
	selected := projectReferencePlan(t, f, "现有方案")
	candidate := projectReferencePlan(t, f, "检查后移除方案")
	var current model.ReleaseWorkflow
	if err := f.db.First(&current, "uuid = ?", f.workflow.ID).Error; err != nil {
		t.Fatal(err)
	}
	saved := projectReferenceSave(t, f, ctx, projectReferenceInput(f, selected.ID, current.Revision))
	injected := false
	if err := f.db.Callback().Update().Before("gorm:update").Register("test:remove_before_workflow_lock", func(tx *gorm.DB) {
		if injected || tx.Statement.Table != "applications" {
			return
		}
		injected = true
		row := model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: f.app.ProjectID, ResourceKind: "build_plan", ResourceID: candidate.ID, IsRemoved: true}
		if err := tx.Session(&gorm.Session{NewDB: true}).Create(&row).Error; err != nil {
			tx.AddError(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer f.db.Callback().Update().Remove("test:remove_before_workflow_lock")
	if _, err := f.service.SaveApplicationWorkflow(ctx, f.app.ID, f.workflow.ID, scope.UserID, projectReferenceInput(f, candidate.ID, saved.Workflow.Revision)); !errors.Is(err, ErrApplicationProjectResourceRemoved) {
		t.Fatalf("锁前检查后撤销未阻断保存: %v", err)
	}
	if !injected {
		t.Fatal("未覆盖锁后重新校验路径")
	}
	var stored model.ReleaseWorkflow
	if err := f.db.First(&stored, "uuid = ?", f.workflow.ID).Error; err != nil || stored.Revision != saved.Workflow.Revision || stored.Stages[0].Tasks[0].Config.BuildPlanID != selected.ID {
		t.Fatalf("拒绝后改写了流水线: %+v %v", stored, err)
	}
}

func TestApplicationProjectReferencesGuardRepositoryAndNamedVariableInputs(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx := projectReferenceOrdinaryOwner(t, f)
	repo := model.GitRepository{ID: uuid.NewString(), Name: "已移除新仓库", Provider: model.GitProviderGeneric, CloneURL: "https://example.com/removed.git", DefaultBranch: "main", AuthType: model.GitAuthNone, IsActive: true}
	f.put(t, &repo)
	projectReferenceRemove(t, f, "repository", repo.ID)
	if _, err := f.service.UpdateApplication(ctx, f.app.ID, ApplicationInput{Name: f.app.Name, RepositoryID: repo.ID}); !errors.Is(err, ErrApplicationProjectResourceRemoved) {
		t.Fatalf("换库可绕过项目移除: %v", err)
	}
	projectReferenceRemove(t, f, "repository", f.repoID)
	if _, err := f.service.UpdateApplication(ctx, f.app.ID, ApplicationInput{Name: f.app.Name, RepositoryID: f.repoID}); err != nil {
		t.Fatalf("原已保存仓库不能继续编辑应用: %v", err)
	}
	variable := model.DeliveryVariable{ID: uuid.NewString(), Name: "REMOVED_ENV", Kind: "plain", Usage: "build", ScopeKey: uuid.NewString(), IsActive: true}
	otherEnvironment := model.Environment{ID: uuid.NewString(), Name: "其他环境"}
	f.put(t, &otherEnvironment)
	variable.EnvironmentID = otherEnvironment.ID
	f.put(t, &variable)
	projectReferenceRemove(t, f, "delivery_variable", variable.ID)
	ctx = database.WithProjectResourceVisibility(ctx, database.ProjectResourceVisibility{ProjectID: f.app.ProjectID, Tables: map[string]string{"delivery_variables": "delivery_variable"}})
	proposed := model.WorkflowNode{Type: model.WorkflowNodeShell, Config: model.WorkflowNodeConfig{VariableNames: []string{variable.Name}}}
	if err := f.service.validateWorkflowProjectResourceInputs(ctx, f.app.ID, proposed, nil); err != nil {
		t.Fatalf("同名其他环境变量不应被当作当前引用: %v", err)
	}
	proposed.Config.VariableEnvironmentID = otherEnvironment.ID
	if err := f.service.validateWorkflowProjectResourceInputs(ctx, f.app.ID, proposed, nil); !errors.Is(err, ErrApplicationProjectResourceRemoved) {
		t.Fatalf("名称变量可引入已移除准确环境值: %v", err)
	}
	f.workflow.Source = proposed
	if err := f.db.Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.workflow.ID).Select("source").Updates(&model.ReleaseWorkflow{Source: proposed}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.service.validateWorkflowProjectResourceInputs(ctx, f.app.ID, proposed, nil); err != nil {
		t.Fatalf("已保存名称引用不应失效: %v", err)
	}
}

func TestApplicationProjectReferencesGuardNewWorkflowCreationEntrypoints(t *testing.T) {
	for _, entry := range []string{"通用发布", "Compose发布", "公共流水线"} {
		t.Run(entry, func(t *testing.T) {
			f := newApplicationCatalogOwnerFixture(t, true)
			ctx := projectReferenceOrdinaryOwner(t, f)
			scope, _ := database.DepartmentScopeFromContext(ctx)
			plan := projectReferencePlan(t, f, "已移除构建")
			projectReferenceRemove(t, f, "build_plan", plan.ID)
			var workflowsBefore, plansBefore int64
			f.db.Model(&model.ReleaseWorkflow{}).Count(&workflowsBefore)
			f.db.Model(&model.DeploymentPlan{}).Count(&plansBefore)
			var err error
			switch entry {
			case "通用发布":
				_, err = f.service.CreateDeliveryWorkflow(ctx, f.app.ID, scope.UserID, DeliveryWorkflowInput{Kind: model.DeploymentPlanScript, Name: "新增发布流程", BuildPlanID: plan.ID, WorkflowTemplateID: "builtin", DeploymentPlanID: "builtin"})
			case "Compose发布":
				_, err = f.service.CreateComposeDeliveryWorkflow(ctx, f.app.ID, scope.UserID, ComposeDeliveryInput{ComposeYAML: "services:\n  app:\n    image: registry.example.com/app:${EDO_IMAGE_TAG}\n", Services: []ComposeServiceBuild{{Service: "app", BuildPlanID: plan.ID}}})
			case "公共流水线":
				template := model.ReleaseWorkflowTemplate{ID: uuid.NewString(), Name: "移除的公共流水线", SchemaVersion: model.WorkflowSchemaVersion, Revision: 1, IsActive: true}
				f.put(t, &template)
				projectReferenceRemove(t, f, "workflow_template", template.ID)
				_, err = f.service.CreateApplicationWorkflow(ctx, f.app.ID, scope.UserID, WorkflowCreateInput{Name: "新关联流水线", WorkflowTemplateID: template.ID})
			}
			if !errors.Is(err, ErrApplicationProjectResourceRemoved) {
				t.Fatalf("新建入口未阻断已移除引用: %v", err)
			}
			var workflowsAfter, plansAfter int64
			f.db.Model(&model.ReleaseWorkflow{}).Count(&workflowsAfter)
			f.db.Model(&model.DeploymentPlan{}).Count(&plansAfter)
			if workflowsAfter != workflowsBefore || plansAfter != plansBefore {
				t.Fatalf("失败留下部分资源: workflows=%d/%d plans=%d/%d", workflowsBefore, workflowsAfter, plansBefore, plansAfter)
			}
		})
	}
}

func TestApplicationProjectReferencesValidationRejectsRemovedPlansBeforeSnapshot(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx := projectReferenceOrdinaryOwner(t, f)
	plan := model.DeploymentPlan{ID: uuid.NewString(), Name: "不可新引用的部署方案", Kind: model.DeploymentPlanKubernetes, Description: "未授权方案内容", IsActive: true, TimeoutSeconds: 600}
	f.put(t, &plan)
	projectReferenceRemove(t, f, "deployment_plan", plan.ID)
	input := projectReferenceInput(f, "", 1)
	input.Stages[0].Tasks[0].Type = model.WorkflowNodeDeploy
	input.Stages[0].Tasks[0].Config = model.WorkflowNodeConfig{DeploymentPlanID: plan.ID}
	for _, validate := range []func() (*WorkflowResult, error){func() (*WorkflowResult, error) { return f.service.ValidateWorkflow(ctx, f.app.ID, input) }, func() (*WorkflowResult, error) {
		return f.service.ValidateApplicationWorkflow(ctx, f.app.ID, f.workflow.ID, input)
	}} {
		result, err := validate()
		if !errors.Is(err, ErrApplicationProjectResourceRemoved) || result != nil {
			t.Fatalf("校验入口回显了新引用的已移除方案: %+v %v", result, err)
		}
	}
	if input.Stages[0].Tasks[0].Config.DeploymentOverride != nil {
		t.Fatal("拒绝前不应冻结并回填方案快照")
	}
}

func TestApplicationProjectReferencesCreateRechecksAfterRepositoryLock(t *testing.T) {
	for _, kind := range []string{"repository", "workflow_template"} {
		t.Run(kind, func(t *testing.T) {
			f := newApplicationCatalogOwnerFixture(t, true)
			ctx := projectReferenceOrdinaryOwner(t, f)
			scope, _ := database.DepartmentScopeFromContext(ctx)
			input := ApplicationInput{Name: "create_after_resource_removal", RepositoryID: f.repoID, EmptyWorkflow: true}
			removedID := f.repoID
			if kind == "workflow_template" {
				template := model.ReleaseWorkflowTemplate{ID: uuid.NewString(), Name: "创建时模板", SchemaVersion: model.WorkflowSchemaVersion, Revision: 1, IsActive: true, Source: projectReferenceInput(f, "", 1).Source}
				f.put(t, &template)
				input.WorkflowTemplateID = template.ID
				removedID = template.ID
			}
			ctx = database.WithProjectResourceVisibility(ctx, database.ProjectResourceVisibility{ProjectID: f.app.ProjectID, Tables: map[string]string{"git_repositories": "repository", "release_workflow_templates": "workflow_template"}})
			injected := false
			if err := f.db.Callback().Update().Before("gorm:update").Register("test:create_resource_remove_on_repo_lock", func(tx *gorm.DB) {
				if injected || tx.Statement.Table != "git_repositories" {
					return
				}
				injected = true
				row := model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: f.app.ProjectID, ResourceKind: kind, ResourceID: removedID, IsRemoved: true}
				if err := tx.Session(&gorm.Session{NewDB: true}).Create(&row).Error; err != nil {
					tx.AddError(err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			defer f.db.Callback().Update().Remove("test:create_resource_remove_on_repo_lock")
			if app, err := f.service.CreateApplication(ctx, scope.UserID, input); !errors.Is(err, ErrApplicationProjectResourceRemoved) || app != nil {
				t.Fatalf("初读后撤销仍创建新应用或错误不准确: %+v %v", app, err)
			}
			if !injected {
				t.Fatal("未覆盖初读后、仓库锁边界发生关联变化")
			}
			var apps int64
			if err := f.db.Model(&model.Application{}).Where("name = ?", input.Name).Count(&apps).Error; err != nil || apps != 0 {
				t.Fatalf("拒绝后留下应用: count=%d %v", apps, err)
			}
		})
	}
}

func TestApplicationProjectReferencesUpdateLocksRepositoryBeforeProjectAndRechecks(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx := projectReferenceOrdinaryOwner(t, f)
	candidate := model.GitRepository{ID: uuid.NewString(), Name: "并发移除的新仓库", Provider: model.GitProviderGeneric, CloneURL: "https://example.com/candidate.git", DefaultBranch: "main", AuthType: model.GitAuthNone, IsActive: true}
	f.put(t, &candidate)
	events := []string{}
	injected := false
	if err := f.db.Callback().Update().Before("gorm:update").Register("test:update_resource_lock_order", func(tx *gorm.DB) {
		if tx.Statement.Table == "applications" {
			events = append(events, "app")
		}
		if injected || tx.Statement.Table != "git_repositories" {
			return
		}
		events = append(events, "repository")
		injected = true
		row := model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: f.app.ProjectID, ResourceKind: "repository", ResourceID: candidate.ID, IsRemoved: true}
		if err := tx.Session(&gorm.Session{NewDB: true}).Create(&row).Error; err != nil {
			tx.AddError(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer f.db.Callback().Update().Remove("test:update_resource_lock_order")
	if err := f.db.Callback().Query().Before("gorm:query").Register("test:update_project_lock_order", func(tx *gorm.DB) {
		if tx.Statement.Table == "projects" {
			if _, exists := tx.Statement.Clauses["FOR"]; exists {
				events = append(events, "project")
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer f.db.Callback().Query().Remove("test:update_project_lock_order")
	if app, err := f.service.UpdateApplication(ctx, f.app.ID, ApplicationInput{Name: f.app.Name, RepositoryID: candidate.ID}); !errors.Is(err, ErrApplicationProjectResourceRemoved) || app != nil {
		t.Fatalf("换库没有复查锁后移除状态: %+v %v", app, err)
	}
	repositoryAt, projectAt := -1, -1
	for i, event := range events {
		if event == "repository" && repositoryAt < 0 {
			repositoryAt = i
		}
		if event == "project" && projectAt < 0 {
			projectAt = i
		}
	}
	if repositoryAt < 0 || projectAt < 0 || repositoryAt >= projectAt {
		t.Fatalf("仓库->项目锁顺序反转，可能与取消关联形成死锁: %v", events)
	}
	var stored model.Application
	if err := f.db.First(&stored, "uuid = ?", f.app.ID).Error; err != nil || stored.RepositoryID != f.repoID {
		t.Fatalf("拒绝后改写了原仓库关联: %+v %v", stored, err)
	}
}
