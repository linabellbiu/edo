package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"gorm.io/gorm"

	"edo/internal/config"
	"edo/internal/credential"
	"edo/internal/deployment"
	"edo/internal/model"
	"edo/internal/repository"
)

func activatePushWorkflows(t *testing.T, s *Service, app *model.Application, branches ...string) []string {
	t.Helper()
	var ids []string
	for i, branch := range branches {
		ctx := deliveryTestContext()
		name := fmt.Sprintf("分支发布%d", i+1)
		created, err := s.CreateApplicationWorkflow(ctx, app.ID, "admin", WorkflowCreateInput{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		workflow := created.Workflow
		source := model.WorkflowNode{ID: "source", Name: "代码源", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Branch: branch, Events: []string{"push"}}}
		host := fmt.Sprintf("deploy-host-%d", i+1)
		target := model.DeploymentTarget{Name: name, Platform: model.DeploymentSSH, EnvironmentID: "host-group", HostID: host, WorkingDirectory: "/srv/app"}
		deploymentPlanTargetInput(t, s, target)
		plan := &model.WorkflowDeploymentPlan{
			Name: name, Kind: model.DeploymentPlanScript, Script: "printf deployed", TimeoutSeconds: 120,
			DeploymentTarget: &model.DeploymentTarget{Platform: target.Platform, EnvironmentID: target.EnvironmentID, HostIDs: []string{host}, WorkingDirectory: target.WorkingDirectory},
			ExecutionConfig:  &model.DeploymentExecutionConfig{DeploymentInputVersion: 1},
		}
		node := model.WorkflowNode{ID: "deploy", Name: "发布服务", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentSource: "inline", InlineDeploymentPlan: plan}}
		if _, err := s.SaveApplicationWorkflow(ctx, app.ID, workflow.ID, "admin", WorkflowInput{
			SchemaVersion: model.WorkflowSchemaVersion, Name: name, Revision: workflow.Revision,
			Activate: true, Source: source, Stages: []model.WorkflowStage{{ID: "deployment", Name: "部署", Tasks: []model.WorkflowNode{node}}},
		}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, workflow.ID)
	}
	return ids
}

func TestSyncApplicationRealGitBranchFanout(t *testing.T) {
	s, db, keys, repoID := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin")
	ctx := deliveryTestContext()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "branch_fanout", RepositoryID: repoID})
	if err != nil {
		t.Fatal(err)
	}
	// 仅模拟目标主机执行，部署任务、运行快照、发布记录与实例查询均走正式业务逻辑。
	runner := &deploymentHostsRunner{}
	deployments := deployment.NewService(db, nil, nil, runner, nil, "", s.logger)
	deployments.ConfigureReleaseVariables(keys, s.deliveryAccess)
	s.ConfigureExecution(s.docker, deployments, s.logger)
	ids := activatePushWorkflows(t, s, app, "main", "main", "feature/*")
	settings, err := s.UpdateInstanceEnvironments(ctx, app.ID, model.InstanceEnvironmentSettings{Environments: []model.InstanceEnvironment{
		{Name: "生产", WorkflowIDs: ids[:1]}, {Name: "测试", WorkflowIDs: ids[1:2]}, {Name: "开发", WorkflowIDs: ids[2:]},
	}})
	if err != nil {
		t.Fatal(err)
	}

	// 仅在隔离测试库指向本地 Git，使用正式客户端读分支与提交说明。
	dir := t.TempDir()
	remote, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := remote.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	commit := func(message string) plumbing.Hash {
		t.Helper()
		hash, err := tree.Commit(message, &git.CommitOptions{
			AllowEmptyCommits: true, Author: &object.Signature{Name: "测试", Email: "test@example.invalid", When: time.Now()},
		})
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	setBranch := func(branch string, hash plumbing.Hash) {
		t.Helper()
		if err := remote.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(branch), hash)); err != nil {
			t.Fatal(err)
		}
	}
	setBranch("feature/orders", commit("初始版本"))
	if err := db.Model(&model.GitRepository{}).Where("uuid = ?", repoID).Update("clone_url", dir).Error; err != nil {
		t.Fatal(err)
	}
	s.repositories = repository.NewService(db, keys, credential.NewService(db, keys), repository.NewGitClient(config.Git{Timeout: 10 * time.Second}), repository.WithCheckoutDirectory(t.TempDir()))
	if _, run, err := s.SyncApplication(t.Context(), app.ID, "poll"); err != nil || run != nil {
		t.Fatalf("首次检查应只建立基线: run=%v err=%v", run, err)
	}
	feature := commit("订单功能")
	setBranch("feature/orders", feature)
	main := commit("主分支发布")
	setBranch("ignored", main)
	if _, run, err := s.SyncApplication(t.Context(), app.ID, "poll"); err != nil || run == nil {
		t.Fatalf("分支变更未触发: run=%v err=%v", run, err)
	}
	if _, run, err := s.SyncApplication(t.Context(), app.ID, "poll"); err != nil || run != nil {
		t.Fatalf("未变化的分支被重复触发: run=%v err=%v", run, err)
	}
	var runs []model.PipelineRun
	if err := db.Where("application_id = ?", app.ID).Find(&runs).Error; err != nil {
		t.Fatal(err)
	}
	branches := map[string]string{ids[0]: "main", ids[1]: "main", ids[2]: "feature/orders"}
	if len(runs) != len(branches) {
		t.Fatalf("运行数异常: %d", len(runs))
	}
	triggered := map[string]string{}
	jobs := map[string]bool{}
	for _, run := range runs {
		branch, ok := branches[run.WorkflowID]
		if !ok || triggered[run.WorkflowID] != "" || run.Trigger != "poll_push" || run.Ref != "refs/heads/"+branch || run.TargetBranch != branch {
			t.Fatalf("触发分支与流水线不匹配或重复: workflow=%s ref=%s target=%s", run.WorkflowID, run.Ref, run.TargetBranch)
		}
		triggered[run.WorkflowID] = run.ID
		sha, title := main.String(), "主分支发布"
		if branch == "feature/orders" {
			sha, title = feature.String(), "订单功能"
		}
		if run.CommitSHA != sha || run.CommitMessage != title || run.Status != model.PipelineRunRunning || run.ExecutionJobID == "" || jobs[run.ExecutionJobID] {
			t.Fatalf("未独立固定对应的提交并调度: branch=%s sha=%s title=%s status=%s job=%s", branch, run.CommitSHA, run.CommitMessage, run.Status, run.ExecutionJobID)
		}
		jobs[run.ExecutionJobID] = true
		var job model.Job
		if err := db.First(&job, "uuid = ?", run.ExecutionJobID).Error; err != nil || job.Kind != "pipeline.deploy" {
			t.Fatalf("缺少部署任务: %s %v", job.Kind, err)
		}
		var payload DeployTaskPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.PipelineRunID != run.ID || payload.WorkflowNodeID != run.CurrentNodeID {
			t.Fatalf("任务投递与实际运行不一致: %+v %v", payload, err)
		}
		if err := db.Model(&job).Update("status", model.JobRunning).Error; err != nil {
			t.Fatal(err)
		}
		if err := s.ExecuteDeployTask(ctx, payload, job.ID); err != nil {
			t.Fatal(err)
		}
		var source model.PipelineRunRepository
		if err := db.First(&source, "pipeline_run_id = ?", run.ID).Error; err != nil || source.RepositoryID != repoID || source.Ref != run.Ref || source.CommitSHA != sha {
			t.Fatalf("运行检出来源与触发不一致: source=%+v err=%v", source, err)
		}
		var logs int64
		if err := db.Model(&model.PipelineRunLog{}).Where("pipeline_run_id = ? AND stage = ?", run.ID, "trigger").Count(&logs).Error; err != nil || logs != 1 {
			t.Fatalf("每次运行必须只有一条触发日志: run=%s count=%d err=%v", run.ID, logs, err)
		}
	}
	stored, err := s.InstanceEnvironments(ctx, app.ID)
	if err != nil || !reflect.DeepEqual(stored, settings) {
		t.Fatalf("部署后环境关联异常: %+v %v", stored, err)
	}
	locations, err := deployments.ListApplicationLocations(ctx)
	if err != nil || len(locations) != 3 || len(runner.calls) != 3 {
		t.Fatalf("未按环境生成三个独立部署: locations=%d calls=%v err=%v", len(locations), runner.calls, err)
	}
	for i, env := range stored.Environments {
		branch := branches[env.WorkflowIDs[0]]
		found := false
		for _, loc := range locations {
			if loc.WorkflowID == env.WorkflowIDs[0] {
				found = loc.PipelineRunID == triggered[loc.WorkflowID] && loc.Status == model.DeploymentSucceeded && loc.WorkflowName == fmt.Sprintf("分支发布%d", i+1) &&
					loc.HostID == fmt.Sprintf("deploy-host-%d", i+1) && loc.Ref == "refs/heads/"+branch && loc.TargetBranch == branch
			}
		}
		if !found {
			t.Fatalf("%s 环境未找到对应主机、流水线和分支", env.Name)
		}
	}
}

func TestSyncApplicationPollFailureDoesNotBlockSiblingWorkflow(t *testing.T) {
	s, db, keys, repoID := newPipelineTestService(t)
	client := &pipelineRefLister{refs: repository.RefResult{Branches: []repository.GitRef{{Name: "main", SHA: strings.Repeat("a", 40)}}}}
	s.repositories = repository.NewService(db, keys, credential.NewService(db, keys), client)
	authorizeRegistryTestActors(t, s, "admin")
	app, err := s.CreateApplication(deliveryTestContext(), "admin", ApplicationInput{Name: "branch_recovery", RepositoryID: repoID})
	if err != nil {
		t.Fatal(err)
	}
	ids := activatePushWorkflows(t, s, app, "main", "main")
	if _, run, err := s.SyncApplication(t.Context(), app.ID, "poll"); err != nil || run != nil {
		t.Fatalf("首次检查应只建立基线: run=%v err=%v", run, err)
	}
	const callback = "test:reject_first_workflow"
	blocked := true
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if run, ok := tx.Statement.Dest.(*model.PipelineRun); ok && blocked && run.WorkflowID == ids[0] {
			tx.AddError(errors.New("模拟首条流水线登记失败"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Create().Remove(callback) })
	client.refs.Branches[0].SHA = strings.Repeat("b", 40)
	if _, _, err := s.SyncApplication(t.Context(), app.ID, "poll"); !errors.Is(err, ErrRepositoryTriggerFailed) {
		t.Fatalf("未报告首条流水线错误: %v", err)
	}
	var sibling model.PipelineRun
	if err := db.First(&sibling, "workflow_id = ?", ids[1]).Error; err != nil || sibling.ExecutionJobID == "" {
		t.Fatalf("后续流水线应独立调度: job=%s err=%v", sibling.ExecutionJobID, err)
	}
	blocked = false
	if _, run, err := s.SyncApplication(t.Context(), app.ID, "poll"); err != nil || run == nil || run.WorkflowID != ids[0] || run.ExecutionJobID == "" {
		t.Fatalf("恢复后应只补发失败的流水线: run=%v err=%v", run, err)
	}
	var count int64
	if err := db.Model(&model.PipelineRun{}).Where("application_id = ?", app.ID).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("恢复后出现重复运行: count=%d err=%v", count, err)
	}
}
