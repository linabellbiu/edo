package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/model"
	"edo/internal/sshdeploy"
)

type inlineComposeHomeProbe struct{ calls int }

func (p *inlineComposeHomeProbe) RunHostDeploymentScript(_ context.Context, input sshdeploy.Input) (sshdeploy.Result, error) {
	p.calls++
	_, _ = io.WriteString(input.Stdout, "/home/edo-test")
	return sshdeploy.Result{Started: true}, nil
}

func TestInlineDeploymentPlansStayInWorkflowAndFreezeExecution(t *testing.T) {
	for _, kind := range []model.DeploymentPlanKind{model.DeploymentPlanDocker, model.DeploymentPlanCompose, model.DeploymentPlanComposeStack, model.DeploymentPlanScript, model.DeploymentPlanKubernetes} {
		t.Run(string(kind), func(t *testing.T) {
			s, db, _, repositoryID := newPipelineTestService(t)
			homeProbe := &inlineComposeHomeProbe{}
			ctx := context.Background()
			authorizeRegistryTestActors(t, s, "admin")
			deploymentRegistry := createTestImageRegistry(t, s, "部署仓库")
			buildInput := BuildPlanInput{Name: "自定义方案构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile"}
			platform := model.DeploymentDocker
			if kind == model.DeploymentPlanScript {
				platform = model.DeploymentSSH
				buildInput = BuildPlanInput{Name: "自定义文件构建", Kind: model.BuildPlanScript, Script: "mkdir -p dist", ArtifactPath: "dist"}
			}
			if kind == model.DeploymentPlanComposeStack {
				platform = model.DeploymentSSH
			}
			if kind == model.DeploymentPlanKubernetes || kind == model.DeploymentPlanComposeStack {
				if kind == model.DeploymentPlanKubernetes {
					platform = model.DeploymentKubernetes
				}
				registry, err := s.CreateRegistry(ctx, "admin", RegistryInput{Name: "自定义镜像仓库", Provider: model.RegistryGeneric, Endpoint: "https://registry.example.com", Namespace: "apps"})
				if err != nil {
					t.Fatal(err)
				}
				buildInput.ImageRegistryID = registry.ID
			}
			build, err := s.CreateBuildPlan(ctx, "admin", buildInput)
			if err != nil {
				t.Fatal(err)
			}
			targetInput := deploymentPlanTargetInput(t, s, model.DeploymentTarget{Name: "流水线自定义目标", Platform: platform, EnvironmentID: "inline-environment", HostID: "inline-host", RuntimeID: "inline-runtime", WorkingDirectory: "/srv/inline", Namespace: "default", WorkloadName: "inline-app", ContainerName: "app", RolloutTimeout: 120})
			if kind == model.DeploymentPlanKubernetes {
				ctx = deliveryTestContext()
				targetInput.EnvironmentID = ""
				targetInput.HostID = ""
			}
			definition := &model.WorkflowDeploymentPlan{Name: "当前流水线部署", Kind: kind, TimeoutSeconds: 120, Script: "printf original", ComposeYAML: "services:\n  app:\n    restart: unless-stopped\n", ServiceName: "app", DeploymentTarget: &model.DeploymentTarget{Platform: platform, EnvironmentID: targetInput.EnvironmentID, HostID: targetInput.HostID, RuntimeID: targetInput.RuntimeID, WorkingDirectory: targetInput.WorkingDirectory, Namespace: targetInput.Namespace, WorkloadName: targetInput.WorkloadName, ContainerName: targetInput.ContainerName}}
			if kind == model.DeploymentPlanKubernetes {
				definition.ExecutionConfig = &model.DeploymentExecutionConfig{Kubernetes: model.DefaultKubernetesDeploymentSettings()}
			}
			if model.RequiresDeploymentRegistry(kind) {
				definition.ExecutionConfig = &model.DeploymentExecutionConfig{DeploymentRegistryID: deploymentRegistry.ID, ArtifactBuildPlanID: build.ID}
			}
			if kind == model.DeploymentPlanComposeStack {
				definition.ExecutionConfig.DeploymentRegistryID = buildInput.ImageRegistryID
				definition.ExecutionConfig.Compose = &model.ComposeDeploymentSettings{ProjectName: "inline-app", TagVariable: "${IMAGE_TAG}"}
				definition.ComposeYAML = "services:\n  app:\n    image: registry.example.com/apps/inline_compose_stack:${IMAGE_TAG}\n"
				definition.DeploymentTarget.WorkingDirectory = ""
				s.deployments = deployment.NewService(db, nil, nil, homeProbe, nil, "", nil)
			}
			app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "inline_" + string(kind), RepositoryID: repositoryID, PollIntervalSeconds: 60})
			if err != nil {
				t.Fatal(err)
			}
			workflow, err := s.GetWorkflow(ctx, app.ID)
			if err != nil {
				t.Fatal(err)
			}
			source, stages := testStageWorkflowGraph(build.ID, "")
			var deployID string
			for i := range stages {
				for j := range stages[i].Tasks {
					if stages[i].Tasks[j].Type == model.WorkflowNodeDeploy {
						stages[i].Tasks[j].Config.DeploymentSource = "inline"
						stages[i].Tasks[j].Config.InlineDeploymentPlan = definition
						if kind == model.DeploymentPlanComposeStack {
							stages[i].Tasks[j].Config.ArtifactNodeID = ""
							stages[i].Tasks[j].Config.Compose = &model.ComposeDeploymentSettings{ProjectName: "inline-app", TagVariable: "IMAGE_TAG"}
						}
						deployID = stages[i].Tasks[j].ID
					}
				}
			}
			var plansBefore, targetsBefore int64
			db.Model(&model.DeploymentPlan{}).Count(&plansBefore)
			db.Model(&model.DeploymentTarget{}).Count(&targetsBefore)
			saved, err := s.SaveWorkflow(ctx, app.ID, "admin", WorkflowInput{SchemaVersion: model.WorkflowSchemaVersion, Name: workflow.Workflow.Name, Revision: workflow.Workflow.Revision, Activate: true, Source: source, Stages: stages})
			if err != nil {
				t.Fatalf("自定义方案无法保存启用: %v，问题：%+v", err, saved)
			}
			app, err = s.FindApplication(ctx, app.ID)
			if err != nil {
				t.Fatal(err)
			}
			run, err := s.newResolvedWorkflowRun(ctx, app, app.Workflow, app.Workflow.Source, "manual", "refs/heads/main", "0123456789012345678901234567890123456789", "admin", "", time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := parseWorkflowSnapshot(run)
			if err != nil {
				t.Fatal(err)
			}
			planID, targetID := model.InlineDeploymentIdentity(app.Workflow.ID, deployID)
			if snapshot.DeploymentPlans[deployID].ID != planID || snapshot.DeploymentPlans[deployID].Kind != kind || snapshot.DeploymentTargets[deployID].ID != targetID {
				t.Fatal("自定义方案未完整冻结为可执行快照")
			}
			if kind == model.DeploymentPlanKubernetes && (snapshot.DeploymentPlans[deployID].Kubernetes == nil || snapshot.DeploymentPlans[deployID].Kubernetes.CPURequest != "200m" || snapshot.DeploymentPlans[deployID].Kubernetes.NodePort) {
				t.Fatal("Kubernetes 模板未完整冻结")
			}
			if kind == model.DeploymentPlanKubernetes {
				automationCtx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: app.ProjectID, DepartmentID: app.DepartmentID})
				if _, autoErr := s.newResolvedWorkflowRun(automationCtx, app, app.Workflow, app.Workflow.Source, "poll", "refs/heads/main", "0123456789012345678901234567890123456789", "system", "", time.Now().UTC()); autoErr != nil {
					t.Fatal("自动触发未沿用冻结授权人的模板权限", autoErr)
				}
			}
			if kind == model.DeploymentPlanComposeStack && (snapshot.DeploymentTargets[deployID].WorkingDirectory != "/home/edo-test/edo/inline_compose_stack/config" || !snapshot.DeploymentTargets[deployID].ManagedWorkingDirectory || homeProbe.calls != 1 || definition.DeploymentTarget.WorkingDirectory != "") {
				t.Fatal("自动目录应固定在运行快照中，不能写回方案或变更已有资源")
			}
			var plansAfter, targetsAfter int64
			db.Model(&model.DeploymentPlan{}).Count(&plansAfter)
			db.Model(&model.DeploymentTarget{}).Count(&targetsAfter)
			if plansBefore != plansAfter || targetsBefore != targetsAfter {
				t.Fatal("流水线自定义方案不应创建方案库或目标记录")
			}
			for _, node := range workflowTasks(saved.Workflow.Stages) {
				if node.ID == deployID && (node.Config.DeploymentPlanID != "" || node.Config.InlineDeploymentPlan == nil) {
					t.Fatal("保存的流水线不应绑定虚构的方案库记录")
				}
			}
			definition.Script = "printf changed"
			frozen, err := parseWorkflowSnapshot(run)
			if err != nil || kind == model.DeploymentPlanScript && frozen.DeploymentPlans[deployID].Script != "printf original" {
				t.Fatal("草稿变更影响了已固定运行")
			}
			if kind == model.DeploymentPlanDocker {
				for i := range app.Workflow.Stages {
					for j := range app.Workflow.Stages[i].Tasks {
						task := &app.Workflow.Stages[i].Tasks[j]
						if task.ID == deployID {
							task.Config.InlineDeploymentPlan.ExecutionConfig = &model.DeploymentExecutionConfig{DeploymentRegistryID: deploymentRegistry.ID, DeploymentInputVersion: 1, DeploymentScript: "printf owned-inline", ArtifactBuildPlanID: build.ID}
						}
					}
				}
				updated, saveErr := s.SaveWorkflow(ctx, app.ID, "admin", WorkflowInput{SchemaVersion: model.WorkflowSchemaVersion, Name: app.Workflow.Name, Revision: app.Workflow.Revision, Activate: true, Source: app.Workflow.Source, Stages: app.Workflow.Stages})
				if saveErr != nil {
					t.Fatal("自定义方案执行配置不能保存", saveErr)
				}
				app.Workflow = updated.Workflow
				ownedRun, runErr := s.newResolvedWorkflowRun(ctx, app, app.Workflow, app.Workflow.Source, "manual", "refs/heads/main", "0123456789012345678901234567890123456789", "admin", "", time.Now().UTC())
				if runErr != nil {
					t.Fatal(runErr)
				}
				ownedSnapshot, parseErr := parseWorkflowSnapshot(ownedRun)
				if parseErr != nil {
					t.Fatal(parseErr)
				}
				for _, task := range workflowTasks(ownedSnapshot.Stages) {
					if task.ID == deployID && (task.Config.DeploymentScript != "printf owned-inline" || task.Config.ArtifactNodeID == "") {
						t.Fatal("自定义方案未冻结自己的执行配置")
					}
				}
			}
			otherPlan, otherTarget := model.InlineDeploymentIdentity("another-workflow", deployID)
			if otherPlan == planID || otherTarget == targetID {
				t.Fatal("不同流水线复用了执行身份")
			}
			if kind != model.DeploymentPlanKubernetes {
				t.Run("选用通用方案", func(t *testing.T) {
					checkWorkflowDeploymentPlanCopy(t, s, app, deployID)
				})
			}
		})
	}
}

func checkWorkflowDeploymentPlanCopy(t *testing.T, s *Service, app *model.Application, deployID string) {
	t.Helper()
	ctx := t.Context()
	workflow := app.Workflow
	task, ok := workflowFindNode(workflow.Source, workflow.Stages, deployID)
	if !ok {
		t.Fatal("缺少待部署任务")
	}
	definition := task.Config.InlineDeploymentPlan
	input := DeploymentPlanInput{Name: "通用方案", Kind: definition.Kind, Reusable: true, TimeoutSeconds: definition.TimeoutSeconds,
		Script: definition.Script, ComposeYAML: definition.ComposeYAML, ServiceName: definition.ServiceName, DockerConfig: definition.DockerConfig}
	plan, err := s.CreateDeploymentPlan(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	task.Config.DeploymentSource, task.Config.DeploymentPlanID = "plan", plan.ID
	if definition.Kind == model.DeploymentPlanDocker {
		definition.DockerConfig.EnvironmentVariables = map[string]string{"MODE": "task"}
	}
	_, err = s.SaveApplicationWorkflow(ctx, app.ID, workflow.ID, "admin", WorkflowInput{
		SchemaVersion: workflow.SchemaVersion, Revision: workflow.Revision, TaskID: deployID, Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{task}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteDeploymentPlan(ctx, plan.ID); !errors.Is(err, ErrDeploymentPlanInUse) {
		t.Fatal("任务引用的通用方案未受保护", err)
	}
	input.TimeoutSeconds = 900
	if _, err = s.UpdateDeploymentPlan(ctx, plan.ID, input); err != nil {
		t.Fatal(err)
	}
	reopened, err := s.GetApplicationWorkflow(ctx, app.ID, workflow.ID)
	if err != nil || !reopened.Valid {
		t.Fatalf("重新打开已保存的任务失败 %v %+v", err, reopened)
	}
	workflow = reopened.Workflow
	task, ok = workflowFindNode(workflow.Source, workflow.Stages, deployID)
	if !ok || task.Config.DeploymentSource != "plan" || task.Config.DeploymentPlanID != plan.ID || task.Config.InlineDeploymentPlan == nil ||
		task.Config.InlineDeploymentPlan.DeploymentTarget == nil || task.Config.InlineDeploymentPlan.TimeoutSeconds != definition.TimeoutSeconds {
		t.Fatal("重新打开时丢失来源、任务参数或目标")
	}
	freeze := func() *workflowSnapshot {
		run, err := s.newResolvedWorkflowRun(ctx, app, workflow, workflow.Source, "manual", "refs/heads/main", "0123456789012345678901234567890123456789", "admin", "", time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := parseWorkflowSnapshot(run)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	snapshot := freeze()
	frozen := snapshot.DeploymentPlans[deployID]
	planID, targetID := model.InlineDeploymentIdentity(workflow.ID, deployID)
	if definition.Kind == model.DeploymentPlanDocker && frozen.DockerConfig.EnvironmentVariables["MODE"] != "task" {
		t.Fatal("丢失当前任务独立设置的 Docker 参数")
	}
	if frozen.SourcePlanID != plan.ID || frozen.ID != planID || frozen.TimeoutSeconds != definition.TimeoutSeconds || frozen.Script != definition.Script ||
		frozen.ComposeYAML != definition.ComposeYAML || snapshot.DeploymentTargets[deployID].ID != targetID || snapshot.DeploymentTargets[deployID].HostID != definition.DeploymentTarget.HostID {
		t.Fatalf("运行未保留任务配置、原始来源与执行目标 %+v %+v", frozen, snapshot.TaskFailures)
	}
	if err = s.SetDeploymentPlanActive(ctx, plan.ID, false); err != nil {
		t.Fatal(err)
	}
	if blocked := freeze(); blocked.TaskFailures[deployID] == "" || blocked.DeploymentPlans[deployID].ID != "" {
		t.Fatal("来源已停用，仍然执行了任务快照")
	}
}

func TestInlineDeploymentRejectsAmbiguousSourceAndStripsResourceIdentity(t *testing.T) {
	definition := &model.WorkflowDeploymentPlan{Name: "自定义", Kind: model.DeploymentPlanDocker, TimeoutSeconds: 120, DeploymentTarget: &model.DeploymentTarget{ID: "foreign-target", ProjectID: "foreign-project", DepartmentID: "foreign-department", Platform: model.DeploymentDocker, EnvironmentID: "selected-environment"}}
	node := model.WorkflowNode{ID: "deploy", Name: "部署", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentSource: "inline", DeploymentPlanID: "foreign-plan", InlineDeploymentPlan: definition}}
	if err := sanitizeWorkflowNode(&node); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatal("同时传入两个来源未拒绝")
	}
	node.Config.DeploymentSource = ""
	if err := sanitizeWorkflowNode(&node); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatal("来源未明确时不应同时接受方案编号和任务快照")
	}
	node.Config.DeploymentPlanID = ""
	node.Config.DeploymentSource = "plan"
	if err := sanitizeWorkflowNode(&node); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatal("选择通用方案时必须提供来源编号")
	}
	node.Config.DeploymentSource = "inline"
	if err := sanitizeWorkflowNode(&node); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(node.Config.InlineDeploymentPlan)
	var clean model.WorkflowDeploymentPlan
	if err := json.Unmarshal(encoded, &clean); err != nil {
		t.Fatal(err)
	}
	if clean.DeploymentTarget.ID != "" || clean.DeploymentTarget.ProjectID != "" || clean.DeploymentTarget.DepartmentID != "" {
		t.Fatal("不应接受客户端伪造的目标身份或归属")
	}
	node.Type = model.WorkflowNodeShell
	if err := sanitizeWorkflowNode(&node); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatal("非部署任务接受了自定义部署配置")
	}
}

func TestDisabledDeploymentTaskRejectsUnavailablePlanCopy(t *testing.T) {
	s, db, _, repositoryID := newPipelineTestService(t)
	ctx := t.Context()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "plan_copies", RepositoryID: repositoryID})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := s.GetWorkflow(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := model.DeploymentPlan{Kind: model.DeploymentPlanDocker, IsActive: true, ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, CreatedBy: "admin", TimeoutSeconds: 120}
	definition := &model.WorkflowDeploymentPlan{Name: "任务快照", Kind: base.Kind, TimeoutSeconds: 120, DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentDocker}}
	save := func(id string) error {
		task := model.WorkflowNode{ID: "deploy", Name: "部署", Type: model.WorkflowNodeDeploy, Disabled: true, Config: model.WorkflowNodeConfig{
			DeploymentSource: "plan", DeploymentPlanID: id, InlineDeploymentPlan: definition,
		}}
		_, err := s.SaveApplicationWorkflow(ctx, app.ID, workflow.Workflow.ID, "admin", WorkflowInput{
			SchemaVersion: model.WorkflowSchemaVersion, TaskID: task.ID, Revision: workflow.Workflow.Revision,
			Stages: []model.WorkflowStage{{ID: "publish", Name: "发布", Tasks: []model.WorkflowNode{task}}},
		})
		return err
	}
	if err := save("missing"); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatal("关闭的任务也应拒绝不存在的来源", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*model.DeploymentPlan)
	}{
		{"其他项目", func(p *model.DeploymentPlan) { p.ProjectID = "other-project" }},
		{"其他部门", func(p *model.DeploymentPlan) { p.DepartmentID = "other-department" }},
		{"固定目标", func(p *model.DeploymentPlan) { p.DeploymentTargetID = "fixed-target" }},
		{"类型不同", func(p *model.DeploymentPlan) { p.Kind = model.DeploymentPlanScript }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := base
			plan.ID, plan.Name = tc.name, tc.name
			tc.change(&plan)
			if err := db.Create(&plan).Error; err != nil {
				t.Fatal(err)
			}
			if err := save(plan.ID); !errors.Is(err, ErrInvalidWorkflow) {
				t.Fatal("关闭的任务不应保存无效来源", err)
			}
		})
	}
	plan, err := s.CreateDeploymentPlan(ctx, "admin", DeploymentPlanInput{Name: "任务通用方案", Kind: base.Kind, Reusable: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetDeploymentPlanActive(ctx, plan.ID, false); err != nil {
		t.Fatal(err)
	}
	if err = save(plan.ID); !errors.Is(err, ErrInvalidWorkflow) {
		t.Fatal("关闭的任务不应保存已停用来源", err)
	}
	if err = s.SetDeploymentPlanActive(ctx, plan.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = save(plan.ID); err != nil {
		t.Fatal("关闭的任务应允许保存有效来源", err)
	}
}
