package pipeline

import (
	"testing"

	"edo/internal/model"
)

func TestCreateApplicationEnablesDockerTemplateWithoutInstanceEnvironment(t *testing.T) {
	s, _, _, repoID := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin")
	ctx := deliveryTestContext()
	build, err := s.CreateBuildPlan(ctx, "admin", BuildPlanInput{
		Name: "容器构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 主机组只用于确定执行目标，应用不创建实例环境。
	target := deploymentPlanTargetInput(t, s, model.DeploymentTarget{
		Name: "执行主机", Platform: model.DeploymentDocker, RuntimeID: "local", RolloutTimeout: 120,
	})
	source, stages := testStageWorkflowGraph(build.ID, "")
	stages = []model.WorkflowStage{stages[0], stages[len(stages)-1]}
	stages[1].Tasks[0].Config = model.WorkflowNodeConfig{
		DeploymentSource: "inline",
		InlineDeploymentPlan: &model.WorkflowDeploymentPlan{
			Name: "容器部署", Kind: model.DeploymentPlanDocker, TimeoutSeconds: 120,
			ExecutionConfig: savedRegistryExecutionForTest(t, s, build.ID),
			DeploymentTarget: &model.DeploymentTarget{
				Platform: target.Platform, EnvironmentID: target.EnvironmentID, HostID: target.HostID, RuntimeID: target.RuntimeID,
			},
		},
	}
	template, err := s.CreateWorkflowTemplate(ctx, "admin", WorkflowTemplateInput{WorkflowInput: WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: "主线发布", Activate: true, Source: source, Stages: stages,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !template.Valid || !template.WorkflowTemplate.IsActive {
		t.Fatalf("已有流水线必须有效并已启用: %+v", template.Issues)
	}

	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{
		Name: "orders", RepositoryID: repoID, WorkflowTemplateID: template.WorkflowTemplate.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(app.Workflows) != 1 || app.Workflows[0].WorkflowTemplateID != template.WorkflowTemplate.ID {
		t.Fatal("应用未绑定所选流水线")
	}
	if !app.Workflows[0].IsActive {
		t.Fatal("未创建实例环境时，创建应用并选择已有 Docker 流水线应直接启用")
	}
	tasks := workflowTasks(app.Workflows[0].Stages)
	if len(tasks) != 2 || tasks[1].Disabled || tasks[1].Type != model.WorkflowNodeDeploy || tasks[1].Config.InlineDeploymentPlan == nil ||
		tasks[1].Config.InlineDeploymentPlan.Kind != model.DeploymentPlanDocker {
		t.Fatal("应用应保留已启用的 Docker 容器部署任务")
	}
	settings, err := s.InstanceEnvironments(ctx, app.ID)
	if err != nil || len(settings.Environments) != 0 {
		t.Fatalf("应用不应因选择部署流水线而自动创建实例环境: %+v %v", settings, err)
	}
}
