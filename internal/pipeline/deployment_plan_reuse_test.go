package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"edo/internal/config"
	"edo/internal/credential"
	"edo/internal/deployment"
	"edo/internal/model"
	"edo/internal/repository"
	"edo/internal/sshdeploy"
)

type reusablePlanRunner struct {
	calls []sshdeploy.Input
}

func (r *reusablePlanRunner) RunHostDeploymentScript(_ context.Context, in sshdeploy.Input) (sshdeploy.Result, error) {
	r.calls = append(r.calls, in)
	return sshdeploy.Result{Started: true}, nil
}

func TestReusableDeploymentPlanAcrossApplicationsAndWorkflows(t *testing.T) {
	s, db, keys, repoID := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin")
	ctx := deliveryTestContext()
	// 两个应用跟踪同一仓库的同一分支，仅模拟 SSH 主机执行。
	s.repositories = repository.NewService(db, keys, credential.NewService(db, keys),
		repository.NewGitClient(config.Git{Timeout: 10 * time.Second}), repository.WithCheckoutDirectory(t.TempDir()))
	runner := &reusablePlanRunner{}
	deployments := deployment.NewService(db, nil, nil, runner, nil, "", s.logger)
	deployments.ConfigureReleaseVariables(keys, s.deliveryAccess)
	s.ConfigureExecution(s.docker, deployments, s.logger)

	createApp := func(name string) *model.Application {
		t.Helper()
		app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: name, RepositoryID: repoID, EmptyWorkflow: true})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	orders, billing := createApp("orders"), createApp("billing")
	input := DeploymentPlanInput{
		Name: "通用脚本", Kind: model.DeploymentPlanScript, Script: "printf deployed", TimeoutSeconds: 120,
		Reusable: true, ExecutionConfig: &model.DeploymentExecutionConfig{DeploymentInputVersion: 1},
	}
	plan, err := s.CreateDeploymentPlan(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	type binding struct {
		appID, host, directory, script string
		timeout                        time.Duration
	}
	bindings := map[string]binding{}
	bind := func(app *model.Application, host string) {
		t.Helper()
		created, err := s.CreateApplicationWorkflow(ctx, app.ID, "admin", WorkflowCreateInput{Name: "发布" + host})
		if err != nil {
			t.Fatal(err)
		}
		workflow := created.Workflow
		target := model.DeploymentTarget{Name: host, Platform: model.DeploymentSSH, EnvironmentID: "host-group", HostID: host, WorkingDirectory: "/srv/" + app.Name}
		deploymentPlanTargetInput(t, s, target)
		source := model.WorkflowNode{ID: "source", Name: "代码源", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Events: []string{"push"}, Branch: "main"}}
		definition := &model.WorkflowDeploymentPlan{
			Name: input.Name, Kind: input.Kind, Script: input.Script, TimeoutSeconds: input.TimeoutSeconds, ExecutionConfig: input.ExecutionConfig,
			DeploymentTarget: &model.DeploymentTarget{Platform: target.Platform, EnvironmentID: target.EnvironmentID, HostIDs: []string{host}, WorkingDirectory: target.WorkingDirectory},
		}
		node := model.WorkflowNode{
			ID: "deploy", Name: "发布服务", Type: model.WorkflowNodeDeploy,
			Config: model.WorkflowNodeConfig{DeploymentSource: "plan", DeploymentPlanID: plan.ID, InlineDeploymentPlan: definition},
		}
		saved, err := s.SaveApplicationWorkflow(ctx, app.ID, workflow.ID, "admin", WorkflowInput{
			SchemaVersion: model.WorkflowSchemaVersion, Name: workflow.Name, Revision: workflow.Revision, Activate: true, Source: source,
			Stages: []model.WorkflowStage{{ID: "deployment", Name: "部署", Tasks: []model.WorkflowNode{node}}},
		})
		if err != nil || !saved.Valid {
			t.Fatalf("保存 %s 流水线失败: %v", host, err)
		}
		bindings[workflow.ID] = binding{app.ID, host, target.WorkingDirectory, input.Script, time.Duration(input.TimeoutSeconds) * time.Second}
	}
	bind(orders, "dev")
	bind(orders, "orders-prod")
	bind(billing, "billing-prod")
	if err := s.DeleteDeploymentPlan(ctx, plan.ID); !errors.Is(err, ErrDeploymentPlanInUse) {
		t.Fatalf("引用中的部署方案没有阻止删除: %v", err)
	}

	commit := localWorkflowSource(t, s, repoID)
	poll := func(changed bool) {
		t.Helper()
		for _, app := range []*model.Application{orders, billing} {
			if _, run, err := s.SyncApplication(t.Context(), app.ID, "poll"); err != nil || (run != nil) != changed {
				t.Fatalf("应用 %s 触发异常: changed=%v err=%v", app.Name, run != nil, err)
			}
		}
	}

	execute := func(sha string) {
		t.Helper()
		var runs []model.PipelineRun
		if err := db.Where("commit_sha = ?", sha).Find(&runs).Error; err != nil || len(runs) != len(bindings) {
			t.Fatalf("运行数=%d 预期=%d err=%v", len(runs), len(bindings), err)
		}
		latest := map[string]string{}
		for _, run := range runs {
			b, ok := bindings[run.WorkflowID]
			if !ok || run.ApplicationID != b.appID || latest[run.WorkflowID] != "" {
				t.Fatalf("流水线触发重复或归属错误: %s", run.WorkflowID)
			}
			latest[run.WorkflowID] = run.ID
			snapshot, err := parseWorkflowSnapshot(&run)
			if err != nil {
				t.Fatal(err)
			}
			frozen := snapshot.DeploymentPlans[run.CurrentNodeID]
			if frozen.SourcePlanID != plan.ID || frozen.Script != b.script || snapshot.DeploymentTargets[run.CurrentNodeID].HostID != b.host {
				t.Fatalf("方案或目标快照错误: %s", b.host)
			}
			var job model.Job
			if err := db.First(&job, "uuid = ?", run.ExecutionJobID).Error; err != nil {
				t.Fatal(err)
			}
			var payload DeployTaskPayload
			if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.PipelineRunID != run.ID || payload.WorkflowNodeID != run.CurrentNodeID {
				t.Fatalf("部署任务与运行不匹配: %s %v", run.ID, err)
			}
			if err := db.Model(&job).Update("status", model.JobRunning).Error; err != nil {
				t.Fatal(err)
			}
			before := len(runner.calls)
			if err := s.ExecuteDeployTask(ctx, payload, job.ID); err != nil {
				t.Fatal(err)
			}
			if len(runner.calls) != before+1 {
				t.Fatalf("任务未精确执行一次: %s", b.host)
			}
			call := runner.calls[before]
			if call.HostID != b.host || call.WorkingDirectory != b.directory || call.Timeout != b.timeout || !strings.Contains(call.Script, b.script) {
				t.Fatalf("部署参数被覆盖: host=%s directory=%s timeout=%v", call.HostID, call.WorkingDirectory, call.Timeout)
			}
			if final, err := s.FindRun(ctx, run.ID); err != nil || final.Status != model.PipelineRunSucceeded {
				t.Fatalf("部署运行未成功: %s %v", run.ID, err)
			}
		}
		locations, err := deployments.ListApplicationLocations(ctx)
		if err != nil || len(locations) != len(latest) {
			t.Fatalf("实例数量错误: got=%d want=%d err=%v", len(locations), len(latest), err)
		}
		for _, loc := range locations {
			b := bindings[loc.WorkflowID]
			if loc.PipelineRunID != latest[loc.WorkflowID] || loc.ApplicationID != b.appID || loc.HostID != b.host || loc.Status != model.DeploymentSucceeded {
				t.Fatalf("实例没有指向对应的最新部署: host=%s workflow=%s", loc.HostID, loc.WorkflowID)
			}
			delete(latest, loc.WorkflowID)
		}
	}
	// 已排队的运行和已保存的旧任务使用原配置，更新后新关联的任务采用新版。
	commit("初始化")
	poll(false)
	first := commit("首次发布")
	poll(true)
	input.Script, input.TimeoutSeconds = "printf upgraded", 300
	if _, err := s.UpdateDeploymentPlan(ctx, plan.ID, input); err != nil {
		t.Fatal(err)
	}
	execute(first)
	// 两个应用的开发实例共用主机，工作目录和方案版本不同。
	bind(billing, "dev")
	poll(false)
	second := commit("再次发布")
	poll(true)
	execute(second)

	// 仅删除一个应用的引用不能释放另一个应用仍在使用的方案。
	removeWorkflows := func(app *model.Application) {
		t.Helper()
		for id, b := range bindings {
			if b.appID != app.ID {
				continue
			}
			if err := s.DeleteApplicationWorkflow(ctx, app.ID, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	removeWorkflows(orders)
	if err := s.DeleteDeploymentPlan(ctx, plan.ID); !errors.Is(err, ErrDeploymentPlanInUse) {
		t.Fatalf("账单应用仍在使用的方案没有阻止删除: %v", err)
	}
	removeWorkflows(billing)
	if err := s.DeleteDeploymentPlan(ctx, plan.ID); err != nil {
		t.Fatalf("解除所有引用后删除方案失败: %v", err)
	}
	var records int64
	if err := db.Model(&model.DeploymentRecord{}).Count(&records).Error; err != nil || records != 7 {
		t.Fatalf("移除方案后历史部署记录异常: count=%d err=%v", records, err)
	}
}
