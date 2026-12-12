package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/access"
	dnsmanager "edo/internal/dns"
	"edo/internal/model"
)

func domainTestTasks() (model.WorkflowNode, model.WorkflowNode) {
	deploy := model.WorkflowNode{ID: "publish", Name: "发布", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentPlanID: uuid.NewString()}}
	task := model.WorkflowNode{ID: "domain", Name: "注册域名", Type: model.WorkflowNodeRegisterDomain, Config: model.WorkflowNodeConfig{Domain: &model.WorkflowDomainConfig{DeployNodeID: deploy.ID, DomainID: uuid.NewString(), Label: "preview"}}}
	return deploy, task
}

func TestDomainTaskSelectionAndValidation(t *testing.T) {
	s, db, _, repoID := newPipelineTestService(t)
	ctx := t.Context()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "domain_selection", RepositoryID: repoID, PollIntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	deploy, task := domainTestTasks()
	cfg := task.Config.Domain
	cfg.Label = " "
	if !errors.Is(sanitizeWorkflowNode(&task), ErrInvalidWorkflow) {
		t.Fatal("空标签不能保存")
	}
	cfg.Label = " APP "
	if err := sanitizeWorkflowNode(&task); err != nil || cfg.Label != "app" {
		t.Fatalf("标签未正确规范化：%v", err)
	}
	if err := db.Create(&model.DomainRegistrationPolicy{ID: uuid.NewString(), ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, DomainID: cfg.DomainID, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	first, second := uuid.NewString(), uuid.NewString()
	target := model.DeploymentTarget{ID: uuid.NewString(), HostIDs: []string{first, second}}
	plan := model.DeploymentPlan{ID: deploy.Config.DeploymentPlanID, Kind: model.DeploymentPlanDocker, DeploymentTargetID: target.ID}
	stages := []model.WorkflowStage{{ID: "deploy", Tasks: []model.WorkflowNode{deploy}}, {ID: "domain-stage", Tasks: []model.WorkflowNode{task}}}
	check := func(ctx context.Context, stages []model.WorkflowStage, wantIssue bool) {
		t.Helper()
		issues := s.domainTaskIssues(ctx, app, stages, map[string]model.DeploymentPlan{plan.ID: plan}, map[string]model.DeploymentTarget{target.ID: target})
		if hasWorkflowIssue(issues, "invalid_domain_task") != wantIssue {
			t.Fatalf("域名任务校验错误：%v，预期报错 %v", issues, wantIssue)
		}
	}
	check(ctx, stages, true)
	cfg.HostID = second
	check(ctx, stages, false)
	check(ctx, []model.WorkflowStage{{ID: "same", Tasks: []model.WorkflowNode{deploy, task}}}, true)
	check(access.WithApplicationExecutionAccess(ctx, access.ApplicationExecutionAccess{ApplicationID: app.ID, ProjectID: uuid.NewString()}), stages, true)
	plan.Kind = model.DeploymentPlanKubernetes
	check(ctx, stages, true)
	plan.Kind = model.DeploymentPlanDocker
	cfg.HostID = uuid.NewString()
	check(ctx, stages, true)
	cfg.HostID = second
	if err := db.Model(&model.DomainRegistrationPolicy{}).Where("domain_id = ?", cfg.DomainID).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	check(ctx, stages, true)
	snapshot := &workflowSnapshot{Stages: []model.WorkflowStage{{ID: "deploy"}, stages[1]}, DeploymentPlans: map[string]workflowDeploymentPlanSnapshot{}, DeploymentTargets: map[string]workflowDeploymentTargetSnapshot{}}
	for _, host := range target.HostIDs {
		node := deploy
		node.ID = model.DeploymentHostNodeID(deploy.ID, host)
		node.Config.ExecutionHostID = host
		snapshot.Stages[0].Tasks = append(snapshot.Stages[0].Tasks, node)
		snapshot.DeploymentTargets[node.ID] = workflowDeploymentTargetSnapshot{HostID: host}
		snapshot.DeploymentPlans[node.ID] = workflowDeploymentPlanSnapshot{Kind: plan.Kind}
	}
	if id, err := domainDeploymentNode(snapshot, task); err != nil || id != model.DeploymentHostNodeID(deploy.ID, second) {
		t.Fatalf("没有命中选定主机：%s %v", id, err)
	}
	cfg.HostID = ""
	if _, err := domainDeploymentNode(snapshot, task); !errors.Is(err, dnsmanager.ErrTaskDeployment) {
		t.Fatal("多主机任务没有明确选定主机")
	}
}

type domainRegistrationSpy struct {
	calls                    int
	runID, actorID, deployID string
}

func (s *domainRegistrationSpy) RegisterWorkflowDomain(_ context.Context, run model.PipelineRun, node model.WorkflowNode, deployID, actor string) (model.ApplicationDomain, error) {
	s.calls++
	s.runID, s.actorID, s.deployID = run.ID, actor, deployID
	return model.ApplicationDomain{ID: uuid.NewString(), Name: "preview.example.com", URL: "https://preview.example.com", Status: "active"}, nil
}

func TestDomainTaskExecutionAndAuthorization(t *testing.T) {
	for _, kind := range []string{"成功", "撤权", "跨项目分配"} {
		t.Run(kind, func(t *testing.T) {
			deploy, task := domainTestTasks()
			snap := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "a", Tasks: []model.WorkflowNode{deploy}}, {ID: "b", Tasks: []model.WorkflowNode{task}}}, DeploymentPlans: map[string]workflowDeploymentPlanSnapshot{deploy.ID: {Kind: model.DeploymentPlanDocker}}, DeploymentTargets: map[string]workflowDeploymentTargetSnapshot{deploy.ID: {HostID: uuid.NewString()}}}
			s, db, _, run := newBuildExecutorTestRun(t, snap.Source, snap, nil)
			registrar := &domainRegistrationSpy{}
			s.ConfigureDomainRegistration(registrar)
			ctx := pipelineExecutionTestContext(t.Context(), run)
			state := newNodeRecord(run, deploy, &snap, time.Now().UTC())
			state.DeploymentID, state.Status = uuid.NewString(), model.PipelineRunSucceeded
			if err := db.Create(&state).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
				t.Fatal(err)
			}
			var job model.Job
			if err := db.Where("kind = ?", "pipeline.register_domain").Take(&job).Error; err != nil || job.Subject != "edo.task.pipeline.register_domain" {
				t.Fatalf("没有准确派发注册域名任务：%v", err)
			}
			var payload DomainTaskPayload
			if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.PipelineRunID != run.ID || payload.WorkflowNodeID != task.ID {
				t.Fatalf("任务参数不符：%+v %v", payload, err)
			}
			switch kind {
			case "撤权":
				if err := db.Model(&model.User{}).Where("uuid = ?", run.CreatedBy).Update("is_active", false).Error; err != nil {
					t.Fatal(err)
				}
			case "跨项目分配":
				if err := db.Model(&run).Updates(map[string]any{"access_project_id": uuid.NewString(), "application_project_assignment_id": uuid.NewString()}).Error; err != nil {
					t.Fatal(err)
				}
			}
			err := s.ExecuteDomainTask(ctx, payload, job.ID)
			var finished model.PipelineRun
			if err := db.Take(&finished, "uuid = ?", run.ID).Error; err != nil {
				t.Fatal(err)
			}
			if kind != "成功" {
				if err == nil || registrar.calls != 0 || finished.Status != model.PipelineRunFailed {
					t.Fatalf("未授权任务进入注册流程：%v %d %s", err, registrar.calls, finished.Status)
				}
				return
			}
			if err != nil || registrar.calls != 1 || registrar.runID != run.ID || registrar.actorID != "admin" || registrar.deployID != deploy.ID || finished.Status != model.PipelineRunSucceeded {
				t.Fatalf("注册执行未完成：%v %+v %s", err, registrar, finished.Status)
			}
			if err := s.ExecuteDomainTask(ctx, payload, job.ID); err != nil || registrar.calls != 1 {
				t.Fatalf("已完成任务重复执行：%v", err)
			}
		})
	}
}

func TestDomainTaskRemovalAndWorkflowDeletion(t *testing.T) {
	s, db, _, repoID := newPipelineTestService(t)
	ctx := t.Context()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "domain_remove", RepositoryID: repoID, PollIntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.GetWorkflow(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, task := domainTestTasks()
	task.Disabled = true
	w := saved.Workflow
	w.Stages = []model.WorkflowStage{{ID: "stage", Name: "域名", Tasks: []model.WorkflowNode{task}}}
	if err := db.Save(w).Error; err != nil {
		t.Fatal(err)
	}
	other := *w
	other.RowID, other.ID, other.Name = 0, uuid.NewString(), "另一个流水线"
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	for _, wf := range []string{w.ID, other.ID, ""} {
		nodeID := ""
		if wf != "" {
			nodeID = task.ID
		}
		b := model.ApplicationDomain{ID: uuid.NewString(), WorkflowID: wf, ApplicationID: app.ID, NodeID: nodeID, ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, Name: uuid.NewString() + ".example.com", Status: "active", Claim: "lease", NextAttempt: time.Now().UTC()}
		if err := db.Create(&b).Error; err != nil {
			t.Fatal(err)
		}
	}
	assertState := func(wf, status string) {
		t.Helper()
		var binding model.ApplicationDomain
		if err := db.Where("application_id = ? AND workflow_id = ?", app.ID, wf).Take(&binding).Error; err != nil || binding.Status != status || binding.Claim != "lease" {
			t.Fatalf("回收范围或租约不符：%s %s %v", wf, binding.Status, err)
		}
	}
	input := WorkflowInput{SchemaVersion: model.WorkflowSchemaVersion, Name: w.Name, Source: w.Source, Revision: w.Revision, Stages: []model.WorkflowStage{{ID: "a", Name: "检查", Tasks: []model.WorkflowNode{parallelShell("check")}}}}
	if _, err := s.SaveApplicationWorkflow(ctx, app.ID, w.ID, "admin", input); err != nil {
		t.Fatal(err)
	}
	assertState(w.ID, "releasing")
	assertState(other.ID, "active")
	assertState("", "active")
	if err := s.DeleteApplicationWorkflow(ctx, app.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	assertState(other.ID, "releasing")
	assertState("", "active")
}
