package pipeline

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"edo/internal/dockerengine"
	"edo/internal/model"
)

func TestWorkspaceBuildUsesLocalToolsAndExportsOutputsWithoutDocker(t *testing.T) {
	workspace, outputs := t.TempDir(), t.TempDir()
	tools := t.TempDir()
	if err := os.WriteFile(filepath.Join(tools, "edo-build-tool"), []byte("#!/bin/sh\nprintf '%s' \"$BUILD_VALUE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EDO_DATABASE_DSN", "must-not-inherit")
	var log bytes.Buffer
	input := dockerengine.ScriptContainerInput{SourceDirectory: workspace, OutputDirectory: outputs, Timeout: 30 * time.Second, Environment: map[string]string{"BUILD_VALUE": "built"}, FileVariables: map[string]string{"BUILD_FILE": "file-value"}, Script: "test \"$EDO_CI\" = true\ntest \"$EDO_CI\" = \"$CI\"\ntest \"$EDO_HOME\" = \"$HOME\"\ntest -d \"$EDO_HOME\"\ntest \"$EDO_TMPDIR\" = \"$TMPDIR\"\ntest -d \"$EDO_TMPDIR\"\ntest -z \"${EDO_DATABASE_DSN-}\"\ntest \"$(pwd)\" -ef \"$EXPECTED_WORKSPACE\"\nmkdir -p output .cache\nedo-build-tool > output/app\ncat \"$BUILD_FILE\" > output/config\nprintf cache > .cache/value\nprintf '{\"ok\":true}' > report.json\necho complete\n", SystemEnvironment: map[string]string{"EXPECTED_WORKSPACE": workspace}, NamedOutputs: []dockerengine.ScriptOutput{{Name: "APP", Paths: []string{"output/app", "output/config"}}}, ReportPaths: []string{"report.json"}, CachePaths: []string{".cache"}, Stdout: &log, Stderr: &log}
	result, err := runWorkspaceBuild(context.Background(), input)
	if err != nil || result.ExitCode != 0 {
		t.Fatal(result, err)
	}
	for name, expected := range map[string]string{"app": "built", "config": "file-value"} {
		body, err := os.ReadFile(filepath.Join(result.ArtifactPath, "APP", "output", name))
		if err != nil || string(body) != expected {
			t.Fatal(name, string(body), err)
		}
	}
	canonicalWorkspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Reports["report.json"]) != "{\"ok\":true}" || result.CachePaths[".cache"] != filepath.Join(canonicalWorkspace, ".cache") || !strings.Contains(log.String(), "complete") {
		t.Fatal("报告、缓存或构建日志丢失", result, log.String())
	}
}

func TestWorkspaceBuildRejectsEscapingOutputAndStopsProcessGroup(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "output")); err != nil {
		t.Fatal(err)
	}
	_, err := runWorkspaceBuild(context.Background(), dockerengine.ScriptContainerInput{SourceDirectory: workspace, OutputDirectory: t.TempDir(), Timeout: 30 * time.Second, Script: "true", ArtifactPath: "output"})
	if err == nil {
		t.Fatal("不能导出指向工作区外的链接")
	}
	if err := syscall.Mkfifo(filepath.Join(workspace, "report.pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = runWorkspaceBuild(context.Background(), dockerengine.ScriptContainerInput{SourceDirectory: workspace, Timeout: 30 * time.Second, Script: "true", ReportPaths: []string{"report.pipe"}})
	if err == nil {
		t.Fatal("报告不能读取会阻塞的特殊文件")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = runWorkspaceBuild(ctx, dockerengine.ScriptContainerInput{SourceDirectory: workspace, Timeout: 30 * time.Second, Script: "(sleep 0.4; echo leaked > child-result) &\nwait"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("取消没有返回超时", err)
	}
	time.Sleep(500 * time.Millisecond)
	if _, err = os.Stat(filepath.Join(workspace, "child-result")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("取消后子进程仍在写工作区", err)
	}
}

func TestNewScriptBuildSnapshotUsesWorkspaceAndKeepsHistoricalExecutionMode(t *testing.T) {
	current := buildPlanSnapshot(model.BuildPlan{ID: "plan", Kind: model.BuildPlanScript, RuntimeImage: "node:24-alpine", WorkingDirectory: "subdirectory"})
	if !current.Workspace || current.WorkingDirectory != "." || current.RuntimeImage != "node:24-alpine" {
		t.Fatal("自定义构建必须固定仓库根目录，并为独立构建机保留任务镜像", current)
	}
	historical := workflowBuildPlanSnapshot{Kind: model.BuildPlanScript, RuntimeImage: "alpine:3.22"}
	if historical.Workspace {
		t.Fatal("历史运行不能静默改变执行模式")
	}
	if buildPlanSnapshot(model.BuildPlan{Kind: model.BuildPlanDockerfile}).Workspace {
		t.Fatal("镜像构建不能切换到工作区脚本执行器")
	}
}

func TestCustomBuildRuntimeImagePerTaskAndRun(t *testing.T) {
	s, _, _, repo := newPipelineTestService(t)
	ctx := t.Context()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "runtime_images", RepositoryID: repo})
	if err != nil {
		t.Fatal(err)
	}
	input := BuildPlanInput{Name: "通用脚本", Kind: model.BuildPlanScript, RuntimeImage: "node:24-alpine", Script: "echo ok"}
	plan, err := s.CreateBuildPlan(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := s.GetWorkflow(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	tasks := []model.WorkflowNode{
		{ID: "inherit", Name: "沿用方案", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: plan.ID}},
		{ID: "override", Name: "覆盖方案", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: plan.ID, RuntimeImage: " golang:1.26-alpine "}},
		{ID: "inline", Name: "内联脚本", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{InlineBuild: &model.BuildPlan{
			Kind: model.BuildPlanScript, Script: "echo ok", RuntimeImage: "python:3.13", TimeoutSeconds: 120,
		}}},
	}
	stages := []model.WorkflowStage{{ID: "build", Name: "构建", Tasks: tasks}}
	saved, err := s.SaveWorkflow(ctx, app.ID, "admin", WorkflowInput{SchemaVersion: model.WorkflowSchemaVersion, Name: initial.Workflow.Name, Revision: initial.Workflow.Revision, Activate: true, Source: initial.Workflow.Source, Stages: stages})
	if err != nil || !saved.Valid {
		t.Fatal("同一流水线的任务应能选择不同镜像", err, saved)
	}
	reopened, err := s.GetWorkflow(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	w := reopened.Workflow
	if w.Stages[0].Tasks[0].Config.RuntimeImage != "" || w.Stages[0].Tasks[1].Config.RuntimeImage != "golang:1.26-alpine" {
		t.Fatal("保存任务必须区分继承和覆盖")
	}
	freeze := func() *model.PipelineRun {
		t.Helper()
		run, err := s.newResolvedWorkflowRun(ctx, app, w, w.Source, "manual", "main", strings.Repeat("a", 40), "admin", "", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	first := freeze()
	input.RuntimeImage = "node:26-alpine"
	if _, err := s.UpdateBuildPlan(ctx, plan.ID, input); err != nil {
		t.Fatal(err)
	}
	for run, inherited := range map[*model.PipelineRun]string{first: "node:24-alpine", freeze(): "node:26-alpine"} {
		snapshot, err := parseWorkflowSnapshot(run)
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]string{"inherit": inherited, "override": "golang:1.26-alpine", "inline": "python:3.13"} {
			got := snapshot.BuildPlans[id]
			if !got.Workspace || got.RuntimeImage != want {
				t.Fatalf("任务 %s 的快照镜像错误: got=%q want=%q", id, got.RuntimeImage, want)
			}
		}
	}
}

func TestCustomBuildImageValidationAndHistoricalFallback(t *testing.T) {
	for _, image := range []string{"node", "node:latest", "registry.example:5000/team/app", "invalid image:42"} {
		for _, config := range []model.WorkflowNodeConfig{
			{BuildPlanID: "shared", RuntimeImage: image},
			{InlineBuild: &model.BuildPlan{Kind: model.BuildPlanScript, Script: "echo ok", RuntimeImage: image, TimeoutSeconds: 60}},
		} {
			node := model.WorkflowNode{ID: "build", Name: "构建", Type: model.WorkflowNodeBuild, Config: config}
			if err := sanitizeWorkflowNode(&node); !errors.Is(err, errBuildRuntimeImage) {
				t.Fatalf("未拒绝无效镜像 %q: %v", image, err)
			}
		}
	}
	old := workflowBuildPlanSnapshot{Kind: model.BuildPlanScript, Workspace: true}
	config := model.WorkflowNodeConfig{InlineBuild: &model.BuildPlan{RuntimeImage: "node:24-alpine"}}
	if effectiveBuildRuntimeImage(config, old) != "node:24-alpine" || effectiveBuildRuntimeImage(model.WorkflowNodeConfig{}, old) != model.DefaultRuntimeImage {
		t.Fatal("旧快照应优先使用已记录的内联镜像，缺省时使用默认镜像")
	}
}

func TestWorkspaceBuildTaskPersistsRealArtifactWithoutContainerRunner(t *testing.T) {
	node := model.WorkflowNode{ID: "native-build", Name: "自定义构建", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: "native-plan"}}
	snapshot := workflowSnapshot{SchemaVersion: model.WorkflowSchemaVersion, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "build", Tasks: []model.WorkflowNode{node}}}, BuildPlans: map[string]workflowBuildPlanSnapshot{node.ID: buildPlanSnapshot(model.BuildPlan{ID: "native-plan", Kind: model.BuildPlanScript, Script: "mkdir -p output\nprintf '%s' \"$EDO_PIPELINE_RUN_ID\" > output/result.txt", ArtifactPath: "output", TimeoutSeconds: 30})}}
	service, db, artifacts, run := newBuildExecutorTestRun(t, node, snapshot, map[string]string{"README.md": "native workspace"})
	service.scriptRunner = nil
	if err := service.ExecuteBuildTask(pipelineExecutionTestContext(context.Background(), run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.ID}, run.ExecutionJobID); err != nil {
		t.Fatal("正常构建任务未使用工作区执行器", err)
	}
	var updated model.PipelineRun
	if err := db.Where("uuid = ?", run.ID).First(&updated).Error; err != nil {
		t.Fatal(err)
	}
	if updated.Status != model.PipelineRunSucceeded || updated.ArtifactID == "" {
		t.Fatal("任务成功与制品未持久化", updated.Status, updated.ArtifactID)
	}
	_, file, err := artifacts.OpenDownload(context.Background(), updated.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if body := readTarGzipFile(t, file, "result.txt"); body != run.ID {
		t.Fatal("真实工作区产物内容不匹配", body)
	}
}
