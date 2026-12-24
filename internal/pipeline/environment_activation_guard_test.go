package pipeline

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/environment"
	"edo/internal/infrastructure"
	"edo/internal/model"
)

func TestDeploymentCrossDepartmentWorkflowUsesCurrentAuthority(t *testing.T) {
	f := newInactiveEnvironmentGuardFixture(t)
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
		ProjectID: f.application.ProjectID, DepartmentID: f.application.DepartmentID, UserID: "admin",
	})
	remote := deploymentPlanTargetInput(t, f.service, model.DeploymentTarget{Platform: model.DeploymentDocker, RuntimeID: "remote-docker"})
	cluster := model.KubernetesCluster{ID: "remote-cluster", Name: "测试集群", ProjectID: "remote-project", DepartmentID: "remote-department", IsActive: true}
	if err := f.db.Create(&cluster).Error; err != nil {
		t.Fatal(err)
	}
	moveHost := func(department string) {
		t.Helper()
		for _, resource := range []any{&model.Host{ID: remote.HostID}, &model.DockerEndpoint{ID: remote.RuntimeID}} {
			if err := f.db.Model(resource).Where(resource).Updates(map[string]any{"project_id": cluster.ProjectID, "department_id": department}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	moveHost(cluster.DepartmentID)
	target := *f.plan.DeploymentTarget
	target.HostID, target.RuntimeID, target.EnvironmentID = remote.HostID, remote.RuntimeID, ""
	if err := f.db.Model(&target).Where("uuid = ?", target.ID).Updates(map[string]any{"host_id": target.HostID, "runtime_id": target.RuntimeID, "environment_id": ""}).Error; err != nil {
		t.Fatal(err)
	}
	check := func(wantHost, wantCluster bool) {
		t.Helper()
		kubeTarget := target
		kubeTarget.Platform, kubeTarget.RuntimeID, kubeTarget.HostID = model.DeploymentKubernetes, cluster.ID, ""
		for _, item := range []model.DeploymentTarget{target, kubeTarget} {
			want := wantHost
			if item.Platform == model.DeploymentKubernetes {
				want = wantCluster
			}
			if ok, err := f.service.deploymentEnvironmentAvailable(ctx, f.db, item, "test_cross_department"); ok != want || err != nil && (want || !errors.Is(err, infrastructure.ErrDenied)) {
				t.Fatalf("跨部门 %s 权限检查不符合预期: available=%v want=%v err=%v", item.Platform, ok, want, err)
			}
		}
	}
	check(false, true)
	input := inactiveEnvironmentWorkflowInput(f.draft, true)
	if result, err := f.service.SaveApplicationWorkflow(ctx, f.application.ID, f.draft.ID, "admin", input); err == nil || result != nil && result.Valid {
		t.Fatalf("超管不应启用跨部门主机方案: result=%+v err=%v", result, err)
	}
	moveHost(f.application.DepartmentID)
	check(true, true)
	if result, err := f.service.ValidateApplicationWorkflow(ctx, f.application.ID, f.draft.ID, input); err != nil || !result.Valid {
		t.Fatalf("有效管理员检查未通过: result=%+v err=%v", result, err)
	}
	result, err := f.service.SaveApplicationWorkflow(ctx, f.application.ID, f.draft.ID, "admin", input)
	if err != nil || !result.Valid {
		t.Fatalf("有效管理员保存并启用流水线失败: %v", err)
	}
	run, err := f.service.newResolvedWorkflowRun(ctx, f.application, result.Workflow, result.Workflow.Source,
		"manual", "refs/heads/main", strings.Repeat("c", 40), "admin", "", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil {
		t.Fatal(err)
	}
	frozen := snapshot.DeploymentTargets["deploy"]
	if frozen.HostID != target.HostID || frozen.RuntimeID != target.RuntimeID || run.DepartmentID != f.application.DepartmentID || run.ProjectID != f.application.ProjectID {
		t.Fatalf("冻结时改换了主机或应用归属: host=%q runtime=%q", frozen.HostID, frozen.RuntimeID)
	}
	moveHost(cluster.DepartmentID)
	for _, changes := range []map[string]any{{"is_superuser": false}, {"is_superuser": true, "is_active": false}} {
		if err := f.db.Model(&model.User{}).Where("uuid = ?", "admin").Updates(changes).Error; err != nil {
			t.Fatal(err)
		}
		check(false, false)
	}
}

func TestInactiveHostRejectsExistingDeploymentPlanActivation(t *testing.T) {
	f := newInactiveEnvironmentGuardFixture(t)
	ctx := context.Background()
	if err := f.service.SetDeploymentPlanActive(ctx, f.plan.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SetDeploymentPlanActive(ctx, f.plan.ID, true); err != nil {
		t.Fatalf("主机可用时启用方案失败: %v", err)
	}
	if err := f.service.SetDeploymentPlanActive(ctx, f.plan.ID, false); err != nil {
		t.Fatal(err)
	}
	f.disableHost(t)
	if err := f.service.SetDeploymentPlanActive(ctx, f.plan.ID, true); err == nil {
		t.Error("停用主机仍允许启用旧部署方案")
	}
	var current model.DeploymentPlan
	if err := f.db.First(&current, "uuid = ?", f.plan.ID).Error; err != nil {
		t.Fatal(err)
	}
	if current.IsActive {
		t.Error("被拒绝的启用操作改变了部署方案状态")
	}
}

func TestInactiveHostRejectsWorkflowValidationAndActivation(t *testing.T) {
	for _, operation := range []string{"validate", "activate"} {
		t.Run(operation, func(t *testing.T) {
			f := newInactiveEnvironmentGuardFixture(t)
			f.disableHost(t)
			input := inactiveEnvironmentWorkflowInput(f.draft, true)
			var result *WorkflowResult
			var err error
			if operation == "validate" {
				result, err = f.service.ValidateApplicationWorkflow(context.Background(), f.application.ID, f.draft.ID, input)
				if err != nil {
					t.Fatalf("正常校验入口失败而非返回配置问题: %v", err)
				}
			} else {
				result, err = f.service.SaveApplicationWorkflow(context.Background(), f.application.ID, f.draft.ID, "admin", input)
				if !errors.Is(err, ErrInvalidWorkflow) {
					t.Errorf("启用引用停用主机的工作流未返回配置拒绝: %v", err)
				}
			}
			if result == nil || result.Valid || len(result.Issues) == 0 {
				t.Errorf("停用主机未产生工作流校验问题: result=%+v", result)
			}
			var current model.ReleaseWorkflow
			if err := f.db.First(&current, "uuid = ?", f.draft.ID).Error; err != nil {
				t.Fatal(err)
			}
			if current.IsActive || current.Revision != f.draft.Revision ||
				!reflect.DeepEqual(current.Source, f.draft.Source) || !reflect.DeepEqual(current.Stages, f.draft.Stages) {
				t.Error("校验或拒绝启用后改变了旧工作流状态、版本或业务图")
			}
		})
	}
}

func TestInactiveHostRejectsNewSnapshotWithoutChangingFrozenSnapshot(t *testing.T) {
	f := newInactiveEnvironmentGuardFixture(t)
	ctx := context.Background()
	// activeWorkflow 是正常启用时读到的配置，用于模拟先读配置后停用主机。
	// 此处直接调用既有快照构造边界，不宣称模拟了 HTTP 并发或执行中的 worker。
	old, err := f.service.newResolvedWorkflowRun(ctx, f.application, f.activeWorkflow, f.activeWorkflow.Source,
		"manual", "refs/heads/main", strings.Repeat("a", 40), "admin", "", time.Now().UTC())
	if err != nil {
		t.Fatalf("主机可用时创建快照失败: %v", err)
	}
	frozen := old.WorkflowSnapshot
	if frozen == "" {
		t.Fatal("合法运行没有冻结配置")
	}
	f.disableHost(t)
	next, err := f.service.newResolvedWorkflowRun(ctx, f.application, f.activeWorkflow, f.activeWorkflow.Source,
		"manual", "refs/heads/main", strings.Repeat("b", 40), "admin", "", time.Now().UTC())
	blocked := assertTaskFailureCannotExecute(t, f.service, next, err, "deploy")
	if _, exists := blocked.DeploymentTargets["deploy"]; exists {
		t.Fatal("停用主机进入可执行目标快照")
	}
	if old.WorkflowSnapshot != frozen {
		t.Fatal("主机状态变化修改了已冻结的运行快照")
	}
	snapshot, err := parseWorkflowSnapshot(old)
	if err != nil {
		t.Fatalf("原冻结快照不再可读: %v", err)
	}
	if snapshot.DeploymentTargets["deploy"].EnvironmentID != f.environmentID {
		t.Fatal("原快照未保留原主机组引用")
	}
}

func TestHostGroupStatusDoesNotGateFixedDeploymentTarget(t *testing.T) {
	f := newInactiveEnvironmentGuardFixture(t)
	ctx := context.Background()
	if err := environment.NewService(f.db).SetActive(ctx, f.environmentID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SetDeploymentPlanActive(ctx, f.plan.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SetDeploymentPlanActive(ctx, f.plan.ID, true); err != nil {
		t.Fatalf("主机组停用不应阻断已选主机: %v", err)
	}
	result, err := f.service.SaveApplicationWorkflow(ctx, f.application.ID, f.draft.ID, "admin", inactiveEnvironmentWorkflowInput(f.draft, true))
	if err != nil || !result.Valid {
		t.Fatalf("主机组停用不应阻断流水线启用: result=%+v err=%v", result, err)
	}
	run, err := f.service.newResolvedWorkflowRun(ctx, f.application, result.Workflow, result.Workflow.Source,
		"manual", "refs/heads/main", strings.Repeat("c", 40), "admin", "", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil || snapshot.DeploymentTargets["deploy"].HostID != f.plan.DeploymentTarget.HostID {
		t.Fatalf("分组变化不能改换执行主机: snapshot=%+v err=%v", snapshot, err)
	}
}

func TestReusableDeploymentPlanActivationDoesNotRequireEnvironment(t *testing.T) {
	service, _, _, _ := newPipelineTestService(t)
	plan, err := service.CreateDeploymentPlan(context.Background(), "admin", DeploymentPlanInput{
		Name: "无目标通用方案正向", Kind: model.DeploymentPlanDocker, Reusable: true, TimeoutSeconds: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.DeploymentTargetID != "" {
		t.Fatal("通用方案意外生成执行目标")
	}
	if err := service.SetDeploymentPlanActive(context.Background(), plan.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := service.SetDeploymentPlanActive(context.Background(), plan.ID, true); err != nil {
		t.Fatalf("不应要求尚未绑定执行目标的通用方案选择环境: %v", err)
	}
}

type inactiveEnvironmentGuardFixture struct {
	service        *Service
	db             *gorm.DB
	application    *model.Application
	plan           *model.DeploymentPlan
	draft          *model.ReleaseWorkflow
	activeWorkflow *model.ReleaseWorkflow
	environmentID  string
}

func newInactiveEnvironmentGuardFixture(t *testing.T) inactiveEnvironmentGuardFixture {
	t.Helper()
	service, db, _, repositoryID := newPipelineTestService(t)
	ctx := context.Background()
	authorizeRegistryTestActors(t, service, "admin")
	build, err := service.CreateBuildPlan(ctx, "admin", BuildPlanInput{
		Name: "环境启用边界构建", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile",
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := service.CreateDeploymentPlan(ctx, "admin", DeploymentPlanInput{
		Name: "环境启用边界部署", Kind: model.DeploymentPlanDocker, TimeoutSeconds: 120,
		ExecutionConfig: savedRegistryExecutionForTest(t, service, build.ID),
		DeploymentTarget: deploymentPlanTargetInput(t, service, model.DeploymentTarget{
			Name: "环境启用边界目标", Platform: model.DeploymentDocker, RuntimeID: "local", RolloutTimeout: 120,
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	application, err := service.CreateApplication(ctx, "admin", ApplicationInput{
		Name: "inactive_environment_fixture", RepositoryID: repositoryID, PollIntervalSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := service.GetWorkflow(ctx, application.ID)
	if err != nil {
		t.Fatal(err)
	}
	source, stages := testStageWorkflowGraph(build.ID, plan.ID)
	active, err := service.SaveApplicationWorkflow(ctx, application.ID, workflow.Workflow.ID, "admin", WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: workflow.Workflow.Name, Revision: workflow.Workflow.Revision,
		Activate: true, Source: source, Stages: stages,
	})
	if err != nil || active == nil || !active.Valid || active.Workflow == nil || !active.Workflow.IsActive {
		t.Fatalf("完整有效工作流不能正常启用，不能将此算作环境 RED: result=%+v err=%v", active, err)
	}
	application, err = service.FindApplication(ctx, application.ID)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := service.SaveApplicationWorkflow(ctx, application.ID, active.Workflow.ID, "admin",
		inactiveEnvironmentWorkflowInput(active.Workflow, false))
	if err != nil || draft == nil || !draft.Valid || draft.Workflow == nil || draft.Workflow.IsActive {
		t.Fatalf("正常停用工作流前提失败: result=%+v err=%v", draft, err)
	}
	if plan.DeploymentTarget == nil || plan.DeploymentTarget.EnvironmentID == "" {
		t.Fatal("方案缺少已正常创建的环境目标")
	}
	t.Cleanup(func() {
		for _, record := range []any{&model.PipelineRun{}, &model.Job{}} {
			var count int64
			if err := db.Model(record).Count(&count).Error; err != nil || count != 0 {
				t.Errorf("配置测试意外持久化运行或任务: model=%T count=%d err=%v", record, count, err)
			}
		}
	})
	return inactiveEnvironmentGuardFixture{service: service, db: db, application: application, plan: plan,
		draft: draft.Workflow, activeWorkflow: active.Workflow, environmentID: plan.DeploymentTarget.EnvironmentID}
}

func (f inactiveEnvironmentGuardFixture) disableHost(t *testing.T) {
	t.Helper()
	if err := f.db.Model(&model.Host{}).Where("uuid = ?", f.plan.DeploymentTarget.HostID).Update("is_active", false).Error; err != nil {
		t.Fatalf("停用执行主机失败: %v", err)
	}
	var target model.DeploymentTarget
	if err := f.db.First(&target, "uuid = ?", f.plan.DeploymentTargetID).Error; err != nil || !target.IsActive {
		t.Fatalf("部署目标应仍启用，以单独验证主机停用边界: active=%t err=%v", target.IsActive, err)
	}
}

func inactiveEnvironmentWorkflowInput(workflow *model.ReleaseWorkflow, active bool) WorkflowInput {
	return WorkflowInput{SchemaVersion: workflow.SchemaVersion, Name: workflow.Name, Revision: workflow.Revision,
		Activate: active, Source: workflow.Source, Stages: workflow.Stages}
}
