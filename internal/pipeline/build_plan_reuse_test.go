package pipeline

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"edo/internal/artifact"
	"edo/internal/config"
	"edo/internal/credential"
	"edo/internal/deployment"
	"edo/internal/model"
	"edo/internal/repository"
)

func TestBuildPlanReuseAcrossApplicationsAndWorkflows(t *testing.T) {
	s, db, keys, repoID := newPipelineTestService(t)
	ctx := deliveryTestContext()
	authorizeRegistryTestActors(t, s, "admin")
	artifacts, err := artifact.NewService(db, t.TempDir(), 32*1024*1024, s.logger)
	if err != nil {
		t.Fatal(err)
	}
	s.ConfigureArtifacts(artifacts)
	// 仅模拟 SSH 主机，部署任务由正式服务处理。
	deployments := deployment.NewService(db, nil, nil, &deploymentHostsRunner{}, nil, "", s.logger)
	deployments.ConfigureReleaseVariables(keys, s.deliveryAccess)
	s.ConfigureExecution(s.docker, deployments, s.logger)
	// 使用内置工作区执行构建，产物同时验证源码、方案变量和运行身份。
	input := BuildPlanInput{
		Name: "共用构建", Kind: model.BuildPlanScript,
		Script:       "mkdir -p dist\nprintf '%s|%s|%s' \"$BUILD_VALUE\" \"$EDO_PIPELINE_RUN_ID\" \"$(cat src/input.txt)\" > dist/result.txt\n",
		ArtifactPath: "dist", RuntimeImage: model.DefaultRuntimeImage,
		EnvironmentVariables: map[string]string{"BUILD_VALUE": "v1"}, TimeoutSeconds: 30,
	}
	plan, err := s.CreateBuildPlan(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	newApp := func(name string) *model.Application {
		t.Helper()
		app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: name, RepositoryID: repoID, EmptyWorkflow: true})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	first, second := newApp("shared_a"), newApp("shared_b")
	newFlow := func(app *model.Application, name string) string {
		t.Helper()
		created, err := s.CreateApplicationWorkflow(ctx, app.ID, "admin", WorkflowCreateInput{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		flow := created.Workflow
		source := model.WorkflowNode{ID: "source", Name: "代码源", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Branch: "main", Events: []string{"manual"}}}
		node := model.WorkflowNode{ID: "build", Name: "脚本构建", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: plan.ID}}
		target := model.DeploymentTarget{Name: name, Platform: model.DeploymentSSH, EnvironmentID: "group", HostID: flow.ID, WorkingDirectory: "/srv/app"}
		deploymentPlanTargetInput(t, s, target)
		deploy := model.WorkflowNode{ID: "deploy", Name: "发布", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentSource: "inline", InlineDeploymentPlan: &model.WorkflowDeploymentPlan{
			Name: name, Kind: model.DeploymentPlanScript, Script: "printf deployed", TimeoutSeconds: 120,
			DeploymentTarget: &model.DeploymentTarget{Platform: target.Platform, EnvironmentID: target.EnvironmentID, HostIDs: []string{target.HostID}, WorkingDirectory: target.WorkingDirectory},
			ExecutionConfig:  &model.DeploymentExecutionConfig{DeploymentInputVersion: 1},
		}}}
		if _, err := s.SaveApplicationWorkflow(ctx, app.ID, flow.ID, "admin", WorkflowInput{
			SchemaVersion: model.WorkflowSchemaVersion, Name: name, Revision: flow.Revision, Activate: true, Source: source,
			Stages: []model.WorkflowStage{
				{ID: "build-stage", Name: "构建", Tasks: []model.WorkflowNode{node}},
				{ID: "deploy-stage", Name: "部署", Tasks: []model.WorkflowNode{deploy}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		return flow.ID
	}
	dev, prod, other := newFlow(first, "开发构建"), newFlow(first, "生产构建"), newFlow(second, "其他应用构建")
	if err := s.DeleteBuildPlan(ctx, plan.ID); !errors.Is(err, ErrBuildPlanInUse) {
		t.Fatalf("多个流水线引用中的构建方案应禁止删除，实际为 %v", err)
	}

	// 同仓库、分支、提交、节点标识和构建方案，只让应用、流水线和运行标识不同。
	dir := t.TempDir()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "input.txt"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Add("src/input.txt"); err != nil {
		t.Fatal(err)
	}
	commit, err := tree.Commit("同一份源码", &git.CommitOptions{Author: &object.Signature{Name: "测试", Email: "test@example.invalid", When: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.GitRepository{}).Where("uuid = ?", repoID).Update("clone_url", dir).Error; err != nil {
		t.Fatal(err)
	}
	s.repositories = repository.NewService(db, keys, credential.NewService(db, keys), repository.NewGitClient(config.Git{Timeout: 10 * time.Second}), repository.WithCheckoutDirectory(t.TempDir()))
	queue := func(app *model.Application, workflowID string) *model.PipelineRun {
		t.Helper()
		pending, err := s.PrepareWorkflowRun(ctx, app.ID, workflowID, "admin")
		if err != nil {
			t.Fatal(err)
		}
		run, err := s.ExecuteRun(ctx, pending.ID, "admin", "refs/heads/main", commit.String(), "source")
		if err != nil {
			t.Fatal(err)
		}
		if run.ApplicationID != app.ID || run.WorkflowID != workflowID {
			t.Fatal("排队的运行未绑定到指定应用和流水线")
		}
		return run
	}
	oldDev, oldOther := queue(first, dev), queue(second, other)
	input.EnvironmentVariables = map[string]string{"BUILD_VALUE": "v2"}
	if _, err = s.UpdateBuildPlan(ctx, plan.ID, input); err != nil {
		t.Fatal(err)
	}
	newProd := queue(first, prod)

	build := func(run *model.PipelineRun, version string) string {
		t.Helper()
		if err := s.ExecuteBuildTask(pipelineExecutionTestContext(ctx, *run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: "build"}, run.ExecutionJobID); err != nil {
			t.Fatalf("执行构建失败 %v", err)
		}
		var done model.PipelineRun
		if err := db.First(&done, "uuid = ?", run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&model.Job{}).Where("uuid = ?", done.ExecutionJobID).Update("status", model.JobRunning).Error; err != nil {
			t.Fatal(err)
		}
		if err := s.ExecuteDeployTask(ctx, DeployTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: done.CurrentNodeID}, done.ExecutionJobID); err != nil {
			t.Fatalf("执行部署失败 %v, 上一状态 %s %s %s %s", err, done.Stage, done.CurrentNodeID, done.Status, done.Message)
		}
		if err := db.First(&done, "uuid = ?", run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if done.Status != model.PipelineRunSucceeded || done.ArtifactID == "" {
			t.Fatalf("运行 %s 未成功产出制品，状态为 %s", run.ID, done.Status)
		}
		stored, file, err := artifacts.OpenDownload(ctx, done.ArtifactID)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if stored.PipelineRunID != run.ID || stored.ApplicationID != run.ApplicationID {
			t.Fatalf("运行 %s 的制品来源错误", run.ID)
		}
		if content := readTarGzipFile(t, file, "result.txt"); content != version+"|"+run.ID+"|source" {
			t.Fatalf("运行 %s 未使用排队时的方案 %s，实际产物为 %q", run.ID, version, content)
		}
		var record model.BuildRun
		if err := db.First(&record, "uuid = ?", stored.BuildRunID).Error; err != nil {
			t.Fatal(err)
		}
		if record.Status != model.BuildRunStatusSucceeded || record.BuildPlanID != plan.ID || record.PipelineRunID != run.ID || record.WorkflowNodeID != "build" || record.Ref != run.Ref || record.CommitSHA != commit.String() || record.RepositoryID != repoID || record.ApplicationID != run.ApplicationID {
			t.Fatalf("运行 %s 的构建来源错误", run.ID)
		}
		return stored.ID
	}
	devArtifact := build(oldDev, "v1")
	build(oldOther, "v1")
	prodArtifact := build(newProd, "v2")
	options, err := s.ListRetryRunOptions(ctx, oldDev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(options.BuildNodes) != 1 || len(options.BuildNodes[0].Artifacts) != 1 || options.BuildNodes[0].Artifacts[0].ID != devArtifact {
		t.Errorf("开发流水线重试应仅能沿用自己的制品 %s，实际为 %+v", devArtifact, options.BuildNodes)
	}
	refs, err := s.ListWorkflowRefs(ctx, first.ID, dev)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs.Artifacts) != 1 || refs.Artifacts[0].ID != devArtifact {
		t.Errorf("开发流水线手动执行应仅能选择自己的制品 %s，实际为 %+v", devArtifact, refs.Artifacts)
	}
	pending, err := s.PrepareWorkflowRun(ctx, first.ID, dev, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecuteRunSelection(ctx, pending.ID, "admin", "", "", "source", prodArtifact); !errors.Is(err, ErrManualArtifactInvalid) {
		t.Errorf("手动执行未拒绝生产流水线制品，错误为 %v", err)
	}
	if _, err := s.RetryRunWithArtifacts(ctx, oldDev.ID, "admin", []string{prodArtifact}); !errors.Is(err, ErrRetryArtifactInvalid) {
		t.Errorf("重新执行未拒绝生产流水线制品，错误为 %v", err)
	}
	retry, err := s.RetryRunWithArtifacts(ctx, oldDev.ID, "admin", nil)
	if err != nil || retry.ArtifactID != devArtifact || retry.WorkflowID != dev {
		t.Fatalf("开发流水线默认重试未沿用自己的制品，错误为 %v", err)
	}
}
