package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/access"
	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/repository"
)

func releasePlanKubernetesFixture(t *testing.T, branch string) (*Service, context.Context, *model.ReleasePlan, ReleasePlanExecutionInput) {
	t.Helper()
	s, app, _, _, source, stages := newReusableKubernetesOverrideFixture(t)
	source.Config.Branch = branch
	stages[len(stages)-1].Tasks[0].Config.DeploymentOverride.Kubernetes = json.RawMessage(`{"node_port":false}`)
	saved, err := s.SaveWorkflow(deliveryTestContext(), app.ID, "admin", WorkflowInput{
		Name: app.Workflow.Name, Revision: app.Workflow.Revision, SchemaVersion: model.WorkflowSchemaVersion,
		Source: source, Stages: stages, Activate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	first := createReleasePlanExecutionTestApplication(t, s, s.db, app.RepositoryID, "docker_app")
	second := releasePlanExecutionTestApplication{
		applicationID: app.ID, workflowID: saved.Workflow.ID, workflowRevision: saved.Workflow.Revision, sourceNodeID: source.ID,
	}
	commit := strings.Repeat("e", 40)
	setReleasePlanExecutionTestRefs(s, s.db, s.secrets, commit)
	plan := createReleasePlanExecutionTestPlan(t, s, []releasePlanExecutionTestApplication{first, second})
	for _, row := range []any{
		&model.User{ID: "worker", Username: "worker", DepartmentID: app.DepartmentID, IsActive: true},
		&model.ProjectMember{ProjectID: app.ProjectID, UserID: "worker"},
	} {
		if err := s.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: "worker", DepartmentID: app.DepartmentID, ProjectID: app.ProjectID})
	return s, ctx, plan, releasePlanExecutionTestInput(plan, "kube-preflight", commit, first, second)
}

func TestReleasePlanKubernetesPermissionDeniedBeforeAnyRun(t *testing.T) {
	s, ctx, plan, input := releasePlanKubernetesFixture(t, "main")
	_, err := s.CreateReleasePlanExecution(ctx, plan.ID, "worker", input)
	if !errors.Is(err, ErrKubernetesTemplatePermission) || !strings.Contains(err.Error(), "override_app") ||
		!strings.Contains(err.Error(), "修改工作负载") || !strings.Contains(err.Error(), "修改服务与网络") {
		t.Fatalf("应在全部应用开始前提示缺少的部署权限: %v", err)
	}
	var count int64
	if err := s.db.Model(&model.PipelineRun{}).Where("release_plan_execution_id <> ?", "").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("缺权时已有应用开始: count=%d err=%v", count, err)
	}
}

func TestReleasePlanKubernetesBranchMismatchSkipsPermissionBlock(t *testing.T) {
	s, ctx, plan, input := releasePlanKubernetesFixture(t, "release/*")
	id := plan.Groups[0].Applications[1].ApplicationID
	options, err := s.ListWorkflowRefs(ctx, id, input.Selections[1].WorkflowID, true)
	if err != nil || !options.PermissionDenied || len(options.ReleaseSkippedRefs) != 1 || options.ReleaseSkippedRefs[0] != "refs/heads/main" {
		t.Fatalf("预览未正确标记跳过的分支: %+v err=%v", options, err)
	}
	execution, err := s.CreateReleasePlanExecution(ctx, plan.ID, "worker", input)
	if err != nil {
		t.Fatal(err)
	}
	if releasePlanExecutionItemForApplication(t, execution.Items, id).Status != model.ReleasePlanExecutionItemSkipped {
		t.Fatal("分支不匹配应直接跳过部署")
	}
}

func TestReleasePlanKubernetesArtifactStillRequiresDeploymentPermission(t *testing.T) {
	s, ctx, plan, input := releasePlanKubernetesFixture(t, "release/*")
	app, err := s.FindApplication(ctx, plan.Groups[0].Applications[1].ApplicationID)
	if err != nil {
		t.Fatal(err)
	}
	selection := &input.Selections[1]
	stored := createPreviousManualArtifact(t, s.db, app, selection.CommitSHA)
	selection.Ref, selection.CommitSHA, selection.ArtifactID = "", "", stored.ID
	if _, err := s.CreateReleasePlanExecution(ctx, plan.ID, "worker", input); !errors.Is(err, ErrKubernetesTemplatePermission) {
		t.Fatalf("复用制品不应跳过部署权限: %v", err)
	}
}

func TestManualKubernetesProjectMemberWarningsAndExecution(t *testing.T) {
	s, app, _, plan, source, stages := newReusableKubernetesOverrideFixture(t)
	owner := deliveryTestContext()
	// 与按方案配置生成的常规流水线一致，仅引用已保存的模板，不更改副本及网络。
	stages[len(stages)-1].Tasks[0].Config.DeploymentOverride.Kubernetes = nil
	saved, err := s.SaveWorkflow(owner, app.ID, "admin", WorkflowInput{Name: app.Workflow.Name, Revision: app.Workflow.Revision, SchemaVersion: model.WorkflowSchemaVersion, Source: source, Stages: stages, Activate: true})
	if err != nil {
		t.Fatal(err)
	}
	var admin model.User
	if err := s.db.First(&admin, "uuid = ?", "admin").Error; err != nil {
		t.Fatal(err)
	}
	project, err := s.deliveryAccess.CreateProject(t.Context(), &admin, "接收应用的项目", "", app.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	person, err := s.deliveryAccess.CreateUser(t.Context(), "release_user", "发布员", "correct horse battery staple", nil)
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.deliveryAccess.CreateRole(t.Context(), access.RoleInput{Name: "manual_deployer", DisplayName: "发布员", Permissions: []string{"application.read", "repository.read", "build_plan.read", "deployment_plan.read", "workflow.read", "pipeline_run.execute", "image_registry.read", "image_registry.execute"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := grantProjectRole(t.Context(), s.deliveryAccess, &admin, project.ID, person.ID, role.ID); err != nil {
		t.Fatal(err)
	}
	assignment := model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: app.ID, TargetProjectID: project.ID}
	if err := s.db.WithContext(owner).Create(&assignment).Error; err != nil {
		t.Fatal(err)
	}
	assigned := access.WithApplicationExecutionAccess(database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: person.ID, DepartmentID: app.DepartmentID, ProjectID: app.ProjectID}), access.ApplicationExecutionAccess{ProjectID: project.ID, AssignmentID: assignment.ID, ApplicationID: app.ID})
	if _, err := s.PrepareWorkflowRun(assigned, app.ID, saved.Workflow.ID, person.ID); err == nil {
		t.Fatal("分配应用不能授予来源项目执行权限")
	}
	if err := s.deliveryAccess.RemoveProjectMember(t.Context(), &admin, project.ID, person.ID); err != nil {
		t.Fatal(err)
	}
	member := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: person.ID, DepartmentID: app.DepartmentID, ProjectID: app.ProjectID})
	check := func(result *WorkflowResult, err error) {
		t.Helper()
		if err != nil || result == nil || len(result.Issues) != 1 || result.Issues[0].Code != "deployment_override_permission_denied" || !strings.Contains(result.Issues[0].Message, "修改工作负载") || strings.Contains(result.Issues[0].Message, "服务与网络") {
			t.Fatalf("只应指出真正缺失的工作负载权限: %+v %v", result, err)
		}
	}
	wf := saved.Workflow
	check(s.GetApplicationWorkflow(member, app.ID, wf.ID))
	check(s.ValidateApplicationWorkflow(member, app.ID, wf.ID, WorkflowInput{Name: wf.Name, SchemaVersion: wf.SchemaVersion, Source: wf.Source, Stages: cloneWorkflowStages(wf.Stages), Revision: wf.Revision}))
	commit := strings.Repeat("a", 40)
	s.repositories = repository.NewService(s.db, s.secrets, credential.NewService(s.db, s.secrets), pipelineRefLister{refs: repository.RefResult{Branches: []repository.GitRef{{Name: "main", SHA: commit}}}})
	options, err := s.ListWorkflowRefs(member, app.ID, wf.ID, true)
	if err != nil || !options.PermissionDenied || len(options.PermissionWarnings) != 1 || !strings.Contains(options.PermissionWarnings[0], "修改工作负载") || len(options.Branches) != 1 {
		t.Fatalf("手动选版本须保留选项并提示权限不足: %+v %v", options, err)
	}
	refs, err := s.ListWorkflowRefs(member, app.ID, wf.ID)
	if err != nil || len(refs.PermissionWarnings) != 0 || len(refs.Branches) != 1 {
		t.Fatalf("普通版本读取不受执行预检影响: %+v %v", refs, err)
	}
	if warnings, denied := s.manualKubernetesWarnings(owner, wf); denied || len(warnings) != 0 {
		t.Fatalf("管理员不应误报: %v", warnings)
	}
	disabled := *wf
	disabled.Stages = cloneWorkflowStages(wf.Stages)
	disabled.Stages[len(disabled.Stages)-1].Tasks[0].Disabled = true
	if warnings, denied := s.manualKubernetesWarnings(member, &disabled); denied || len(warnings) != 0 {
		t.Fatalf("停用任务不应预检: %v", warnings)
	}
	run, err := s.newResolvedWorkflowRun(member, app, wf, wf.Source, "manual", "refs/heads/main", commit, person.ID, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil {
		t.Fatal(err)
	}
	deployID := wf.Stages[len(wf.Stages)-1].Tasks[0].ID
	if len(snapshot.TaskFailures) != 1 || !strings.Contains(snapshot.TaskFailures[deployID], "修改工作负载") || strings.Contains(snapshot.TaskFailures[deployID], "服务与网络") {
		t.Fatalf("执行仍应阻止未授权的部署任务，保留其他任务: %v", snapshot.TaskFailures)
	}
	if err := s.db.Model(plan).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	result, err := s.GetApplicationWorkflow(member, app.ID, wf.ID)
	if err != nil || !hasWorkflowIssue(result.Issues, "missing_deployment_plan") {
		t.Fatalf("停用的部署方案仍需提示不可用: %+v %v", result, err)
	}
	if warnings, denied := s.manualKubernetesWarnings(member, wf); denied || len(warnings) != 0 {
		t.Fatalf("不能把已停用方案误报成成员权限不足: %v", warnings)
	}
}

func TestManualKubernetesWarningsRespectTemplateNetworkChanges(t *testing.T) {
	s, app, _, base, _, stages := newReusableKubernetesOverrideFixture(t)
	for _, row := range []any{
		&model.User{ID: "worker", Username: "worker", DepartmentID: app.DepartmentID, IsActive: true},
		&model.ProjectMember{ProjectID: app.ProjectID, UserID: "worker"},
		&model.UserPermission{UserID: "worker", Permission: "kubernetes.workload.update", Effect: model.PermissionAllow},
	} {
		if err := s.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: "worker", DepartmentID: app.DepartmentID, ProjectID: app.ProjectID})
	wf := &model.ReleaseWorkflow{ID: "manual_network", Stages: stages}
	task := &wf.Stages[len(stages)-1].Tasks[0]
	if warnings, denied := s.manualKubernetesWarnings(ctx, wf); denied || len(warnings) != 0 {
		t.Fatalf("普通副本覆盖不要求网络权限: %v", warnings)
	}
	task.Config.DeploymentOverride.PlanSnapshot = model.NewWorkflowDeploymentPlanSnapshot(*base, nil)
	task.Config.DeploymentOverride.Kubernetes = json.RawMessage(`{"node_port":false}`)
	warnings, denied := s.manualKubernetesWarnings(ctx, wf)
	if !denied || len(warnings) != 1 || !strings.Contains(warnings[0], "修改服务与网络") || strings.Contains(warnings[0], "工作负载") {
		t.Fatalf("明确覆盖网络时只提示网络权限: %v", warnings)
	}
	err := s.validateDeploymentOverridePatchPermission(ctx, s.db, task.Config.DeploymentOverride)
	if !errors.Is(err, ErrKubernetesTemplatePermission) || !strings.Contains(KubernetesTemplatePermissionMessage(err), "修改服务与网络") {
		t.Fatal("执行时仍应复核覆盖字段权限", err)
	}
}
