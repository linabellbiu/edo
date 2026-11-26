package projecttransfer

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestLegacyApplicationTransferPreservesSharedDependenciesAndReleaseHistory(t *testing.T) {
	db := testutil.NewDatabase(t)
	svc := New(db, nil)
	source, target := database.DefaultProjectID(database.DefaultDepartmentID), uuid.NewString()
	repo := model.GitRepository{ID: uuid.NewString(), ProjectID: source, Name: "应用仓库", IsActive: true}
	registry := model.ImageRegistry{ID: uuid.NewString(), ProjectID: source, Name: "构建镜像仓库"}
	build := model.BuildPlan{ID: uuid.NewString(), ProjectID: source, Name: "构建方案", ImageRegistryID: registry.ID}
	app := model.Application{ID: uuid.NewString(), ProjectID: source, Name: "移动应用", RepositoryID: repo.ID}
	wf := model.ReleaseWorkflow{ID: uuid.NewString(), ProjectID: source, Name: "发布流程", ApplicationID: app.ID,
		Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: build.ID}}}
	variable := model.DeliveryVariable{ID: uuid.NewString(), ProjectID: source, ApplicationID: app.ID, Name: "CONFIG", Kind: "env", Usage: "build"}
	variable.ScopeKey = model.DeliveryVariableScopeKey(source, app.ID, "", variable.Usage, variable.Name)
	plan := model.ReleasePlan{ID: uuid.NewString(), ProjectID: source, Version: "one", Name: "单应用计划"}
	group := model.ReleaseGroup{ID: uuid.NewString(), ReleasePlanID: plan.ID, Name: "发布"}
	groupApp := model.ReleaseGroupApplication{ID: uuid.NewString(), ReleaseGroupID: group.ID, ApplicationID: app.ID}
	for _, row := range []any{
		&model.Project{ID: target, DepartmentID: database.DefaultDepartmentID, Name: "目标", IsActive: true},
		&repo, &registry, &build, &app, &wf, &variable, &plan, &group, &groupApp,
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: source, DepartmentID: database.DefaultDepartmentID, UserID: uuid.NewString()})
	input := Input{TargetProjectID: target, Resources: []Resource{{Kind: "application", ID: app.ID}}, IncludeDependencies: true,
		Authorize: func(*gorm.DB) error { return nil }, Audit: func(*gorm.DB, Plan) error { return nil }}
	other := model.Application{ID: uuid.NewString(), ProjectID: source, Name: "共享仓库的其他应用", RepositoryID: repo.ID}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	execution := model.ReleasePlanExecution{ID: uuid.NewString(), ProjectID: source, ReleasePlanID: plan.ID, RequestID: "mixed-history", Status: model.ReleasePlanExecutionSucceeded}
	item := model.ReleasePlanExecutionItem{ID: uuid.NewString(), ReleasePlanExecutionID: execution.ID, ReleaseGroupApplicationID: uuid.NewString(), ApplicationID: uuid.NewString(), PipelineRunID: uuid.NewString()}
	// 模拟原计划曾经包含其他应用；历史 ID 不能因当前计划只有一个应用就被隐式转移。
	if err := db.Create(&execution).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	preview, err := svc.Preview(ctx, source, input)
	if !errors.Is(err, ErrApplicationAssignmentRequired) || preview.Confirmation != "" || len(preview.Resources) != 0 {
		t.Fatalf("请求自动检测关联资源仍生成旧迁移计划: %+v %v", preview, err)
	}
	input.Confirmation = "旧客户端缓存的关联资源确认"
	if _, err := svc.Move(ctx, source, input); !errors.Is(err, ErrApplicationAssignmentRequired) {
		t.Fatalf("旧确认仍能迁移共享依赖或发布历史: %v", err)
	}
	for table, id := range map[string]string{"git_repositories": repo.ID, "image_registries": registry.ID, "build_plans": build.ID, "applications": app.ID,
		"release_workflows": wf.ID, "delivery_variables": variable.ID, "release_plans": plan.ID, "release_plan_executions": execution.ID} {
		var project string
		if err := db.Table(table).Where("uuid = ?", id).Pluck("project_id", &project).Error; err != nil || project != source {
			t.Fatalf("%s 未保留原项目: project=%s err=%v", table, project, err)
		}
	}
	var shared model.Application
	if err := db.First(&shared, "uuid = ?", other.ID).Error; err != nil || shared.ProjectID != source || shared.RepositoryID != repo.ID {
		t.Fatalf("其他应用未保留原仓库绑定: %v", err)
	}
	var originalItem model.ReleasePlanExecutionItem
	if err := db.First(&originalItem, "uuid = ?", item.ID).Error; err != nil || originalItem.ReleasePlanExecutionID != execution.ID || originalItem.ApplicationID != item.ApplicationID || originalItem.PipelineRunID != item.PipelineRunID {
		t.Fatalf("发布历史的原执行、应用或流水线关联被改变: %v", err)
	}
}
