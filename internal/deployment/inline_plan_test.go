package deployment

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
)

func TestWorkflowPlanSnapshotRollbackVerifiesSourceAndHost(t *testing.T) {
	s, db, runtimeID := newDeploymentTestService(t)
	ctx := t.Context()
	repository := model.GitRepository{ID: "snapshot-repo", Name: "回退测试仓库", Provider: model.GitProviderGeneric, CloneURL: "https://example.invalid/demo.git", AuthType: model.GitAuthNone}
	app := model.Application{ID: "snapshot-app", Name: "snapshot_app", RepositoryID: repository.ID}
	library := model.DeploymentPlan{ID: "snapshot-plan", Name: "更新后的来源方案", Kind: model.DeploymentPlanDocker, TimeoutSeconds: 600, IsActive: true}
	for _, row := range []any{&repository, &app, &library} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	target := &model.DeploymentTarget{Platform: model.DeploymentDocker, EnvironmentID: dockerTestEnvironmentID, HostIDs: []string{"other-host", dockerTestHostID}, WorkloadName: "sample"}
	inline := &model.WorkflowDeploymentPlan{Name: "任务配置", Kind: library.Kind, TimeoutSeconds: 120, DeploymentTarget: target}
	node := model.WorkflowNode{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{
		DeploymentSource: "plan", DeploymentPlanID: library.ID, InlineDeploymentPlan: inline,
	}}
	workflow := model.ReleaseWorkflow{ID: "snapshot-workflow", ApplicationID: app.ID, Name: "回退测试流水线", SchemaVersion: model.WorkflowSchemaVersion,
		Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{node}}}}
	if err := db.Create(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	nodeID := model.DeploymentHostNodeID(node.ID, dockerTestHostID)
	planID, targetID := model.InlineDeploymentIdentity(workflow.ID, nodeID)
	record := &model.DeploymentRecord{ApplicationID: app.ID, ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, HostID: dockerTestHostID,
		DeploymentPlanID: planID, DeploymentPlanKind: library.Kind, TargetID: targetID, WorkflowNodeID: nodeID, Platform: target.Platform,
		EnvironmentID: target.EnvironmentID, RuntimeID: runtimeID, WorkloadName: target.WorkloadName}
	run := model.PipelineRun{WorkflowID: workflow.ID, WorkflowSnapshot: fmt.Sprintf(`{"deployment_plans":{%q:{"id":%q,"source_plan_id":%q}}}`, nodeID, planID, library.ID)}
	plan, resolved, err := s.rollbackPlanTarget(ctx, record, run)
	if err != nil || plan.ID != planID || plan.TimeoutSeconds != inline.TimeoutSeconds || resolved.ID != targetID || resolved.HostID != record.HostID || resolved.RuntimeID != runtimeID {
		t.Fatalf("回退未使用任务快照和原主机: %+v %+v %v", plan, resolved, err)
	}
	if err := s.checkApplicationBindings(ctx, record); err != nil {
		t.Fatalf("原主机的部署位置应仍有效: %v", err)
	}
	reject := func(reason string, snapshot model.PipelineRun) {
		t.Helper()
		if _, _, err := s.rollbackPlanTarget(ctx, record, snapshot); err == nil {
			t.Fatalf("%s后仍允许回退", reason)
		}
	}
	reject("丢失来源", model.PipelineRun{WorkflowID: workflow.ID})
	malformed := run
	malformed.WorkflowSnapshot = "{"
	if _, _, err := s.rollbackPlanTarget(ctx, record, malformed); err != ErrInvalidTarget {
		t.Fatal("来源快照解析失败应只返回稳定的业务错误", err)
	}
	mismatch := run
	mismatch.WorkflowSnapshot = fmt.Sprintf(`{"deployment_plans":{%q:{"id":%q,"source_plan_id":"other-plan"}}}`, nodeID, planID)
	reject("切换来源", mismatch)
	for _, change := range []struct {
		reason string
		field  string
		value  any
		reset  any
	}{
		{"停用来源", "is_active", false, true},
		{"更换来源类型", "kind", model.DeploymentPlanScript, library.Kind},
		{"绑定固定目标", "deployment_target_id", "other-target", ""},
		{"变更来源项目", "project_id", "other-project", library.ProjectID},
		{"变更来源部门", "department_id", "other-department", library.DepartmentID},
	} {
		if err := db.Model(&library).UpdateColumn(change.field, change.value).Error; err != nil {
			t.Fatal(err)
		}
		reject(change.reason, run)
		if err := db.Model(&library).UpdateColumn(change.field, change.reset).Error; err != nil {
			t.Fatal(err)
		}
	}
	config := &workflow.Stages[0].Tasks[0].Config
	config.DeploymentSource, config.DeploymentPlanID = "inline", ""
	if err := db.Save(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	reject("转为自定义任务", run)
	config.DeploymentSource, config.DeploymentPlanID = "plan", library.ID
	target.HostIDs = []string{"other-host"}
	if err := db.Save(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	reject("移除原主机", run)
	if err := s.checkApplicationBindings(ctx, record); !errors.Is(err, ErrDeploymentNotCurrent) {
		t.Fatalf("移除主机后部署位置应只读: %v", err)
	}
}

func TestInlineDeploymentRollbackChecksCurrentWorkflowWithoutLibraryRecord(t *testing.T) {
	f := newKubernetesRollbackFixture(t, model.DeploymentSucceeded)
	ctx := deploymentExecutionTestContext("project-a")
	environment := model.Environment{ID: "inline-rollback-env", ProjectID: "project-a", DepartmentID: database.DefaultDepartmentID, Name: "自定义部署环境", IsActive: true}
	if err := f.db.WithContext(ctx).Create(&environment).Error; err != nil {
		t.Fatal(err)
	}
	definition := &model.WorkflowDeploymentPlan{Name: "流水线内回退", Kind: model.DeploymentPlanKubernetes, TimeoutSeconds: 30, DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentKubernetes, EnvironmentID: environment.ID, RuntimeID: f.source.RuntimeID, Namespace: f.source.Namespace, WorkloadName: f.source.WorkloadName, ContainerName: f.source.ContainerName}}
	workflow := model.ReleaseWorkflow{ID: "inline-rollback-workflow", ApplicationID: f.source.ApplicationID, ProjectID: "project-a", DepartmentID: database.DefaultDepartmentID, Name: "流水线内回退", SchemaVersion: model.WorkflowSchemaVersion, Revision: 1, IsActive: true, Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentSource: "inline", InlineDeploymentPlan: definition}}}}}}
	if err := f.db.WithContext(ctx).Create(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	planID, targetID := model.InlineDeploymentIdentity(workflow.ID, "deploy")
	f.source.DeploymentPlanID, f.source.TargetID, f.source.WorkflowNodeID, f.source.EnvironmentID = planID, targetID, "deploy", environment.ID
	if err := f.db.WithContext(ctx).Save(&f.source).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.WithContext(ctx).Model(&model.PipelineRun{}).Where("uuid = ?", f.source.PipelineRunID).Update("workflow_id", workflow.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.currentDeployment(ctx, f.source.ID); err != nil {
		t.Fatalf("流水线内 Kubernetes 实例应可读取: %v", err)
	}
	preview, err := f.service.RollbackPreview(ctx, f.source.ID)
	if err != nil || !preview.CanRollback {
		t.Fatalf("没有方案库记录的流水线自定义部署应可按原归属回退: %+v %v", preview, err)
	}
	definition.DeploymentTarget.Namespace = "changed"
	if err := f.db.WithContext(ctx).Save(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.currentDeployment(ctx, f.source.ID); !errors.Is(err, ErrDeploymentNotCurrent) {
		t.Fatalf("已替换的流水线内目标仍可使用实例操作: %v", err)
	}
	preview, err = f.service.RollbackPreview(ctx, f.source.ID)
	if err != nil || preview.CanRollback {
		t.Fatalf("修改当前流水线目标后不应回退原位置: %+v %v", preview, err)
	}
	if f.writes != 0 {
		t.Fatal("预检不应修改工作负载")
	}
}

func TestMultiHostRollbackResolvesExactOriginalHost(t *testing.T) {
	s, db, runtimeID := newDeploymentTestService(t)
	ctx := context.Background()
	target, err := s.CreateTarget(ctx, "admin", TargetInput{Name: "逐主机回退", Platform: model.DeploymentDocker, EnvironmentID: dockerTestEnvironmentID, HostIDs: []string{dockerTestHostID}, WorkloadName: "sample", RolloutTimeout: 120})
	if err != nil {
		t.Fatal(err)
	}
	repository := model.GitRepository{ID: "multi-host-rollback-repository", Name: "回退仓库", Provider: model.GitProviderGeneric, CloneURL: "https://example.invalid/repo.git", AuthType: model.GitAuthNone, CreatedBy: "admin"}
	if err = db.Create(&repository).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Create(&model.Application{ID: "app", Name: "rollback_app", RepositoryID: repository.ID, CreatedBy: "admin"}).Error; err != nil {
		t.Fatal(err)
	}
	definition := &model.WorkflowDeploymentPlan{Name: "逐主机回退", Kind: model.DeploymentPlanDocker, TimeoutSeconds: 120, DeploymentTarget: target}
	workflow := model.ReleaseWorkflow{ID: "multi-host-rollback-workflow", ApplicationID: "app", ProjectID: target.ProjectID, DepartmentID: target.DepartmentID, Name: "逐主机回退", SchemaVersion: 1, Revision: 1, Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentSource: "inline", InlineDeploymentPlan: definition}}}}}}
	if err = db.Create(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	nodeID := model.DeploymentHostNodeID("deploy", dockerTestHostID)
	planID, targetID := model.InlineDeploymentIdentity(workflow.ID, nodeID)
	source := &model.DeploymentRecord{ApplicationID: "app", ProjectID: target.ProjectID, DepartmentID: target.DepartmentID, HostID: dockerTestHostID, RuntimeID: runtimeID, EnvironmentID: dockerTestEnvironmentID, DeploymentPlanID: planID, TargetID: targetID, WorkflowNodeID: nodeID}
	plan, resolved, err := s.rollbackPlanTarget(ctx, source, model.PipelineRun{WorkflowID: workflow.ID})
	if err != nil || plan.ID != planID || resolved.ID != targetID || resolved.HostID != dockerTestHostID {
		t.Fatalf("自定义多主机回退身份错误: %+v %+v %v", plan, resolved, err)
	}
	definition.DeploymentTarget.HostIDs = []string{}
	if err = db.Save(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.rollbackPlanTarget(ctx, source, model.PipelineRun{WorkflowID: workflow.ID}); err == nil {
		t.Fatal("流程已移除主机后不得重新接管原主机")
	}
	library := model.DeploymentPlan{ID: "multi-host-library", Name: "多主机方案库回退", Kind: model.DeploymentPlanDocker, DeploymentTargetID: target.ID, IsActive: true, CreatedBy: "admin"}
	if err = db.Create(&library).Error; err != nil {
		t.Fatal(err)
	}
	source.DeploymentPlanID = library.ID
	source.TargetID = model.DeploymentHostNodeID(target.ID, dockerTestHostID)
	_, resolved, err = s.rollbackPlanTarget(ctx, source, model.PipelineRun{})
	if err != nil || resolved.ID != source.TargetID || resolved.HostID != source.HostID {
		t.Fatalf("库方案多主机回退身份错误: %+v %v", resolved, err)
	}
}
