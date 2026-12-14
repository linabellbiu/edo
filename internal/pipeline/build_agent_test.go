package pipeline

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"edo/internal/buildagent"
	"edo/internal/configuration"
	"edo/internal/model"
)

func TestAgentPipelineWorkspaceBuild(t *testing.T) {
	host := os.Getenv("EDO_TEST_AGENT_DOCKER_HOST")
	if host == "" {
		t.Skip("请指定隔离的本机测试引擎")
	}
	node := model.WorkflowNode{ID: "remote-script", Name: "构建机脚本", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: "plan"}}
	snapshot := workflowSnapshot{SchemaVersion: model.WorkflowSchemaVersion, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "build", Tasks: []model.WorkflowNode{node}}}, BuildPlans: map[string]workflowBuildPlanSnapshot{node.ID: buildPlanSnapshot(model.BuildPlan{ID: "plan", Kind: model.BuildPlanScript, TimeoutSeconds: 45, Script: "test -f /etc/alpine-release\ntest ! -e /run/secrets/edo-agent\nmkdir output\ncat source > output/result", ArtifactPath: "output"})}}
	service, db, artifacts, run := newBuildExecutorTestRun(t, node, snapshot, map[string]string{"source": "generated-by-agent"})
	hub, err := buildagent.New(t.Context(), configuration.NewService(db, nil), slog.Default(), true)
	if err != nil {
		t.Fatal(err)
	}
	service.ConfigureBuildAgents(hub)
	service.scriptRunner = nil
	token, err := hub.Mutate(t.Context(), run.ProjectID, run.CreatedBy, "add", "", buildagent.Update{Name: "local", Capacity: 1, Enabled: new(true), Version: new(0)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(hub)
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "agent-token")
	if err = os.WriteFile(file, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDO_AGENT_URL", srv.URL)
	t.Setenv("EDO_AGENT_TOKEN_FILE", file)
	t.Setenv("EDO_DOCKER_BUILDER_HOST", host)
	t.Setenv("EDO_DOCKER_BUILDER_TLS_CERT_PATH", "")
	t.Setenv("EDO_DOCKER_BUILDER_GC_INTERVAL", "0s")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	done := make(chan error, 1)
	go func() { done <- buildagent.Run(ctx, slog.Default()) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if err := service.ExecuteBuildTask(pipelineExecutionTestContext(ctx, run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.ID}, run.ExecutionJobID); err != nil {
		t.Fatal(err)
	}
	var updated model.PipelineRun
	if err := db.Where("uuid = ?", run.ID).First(&updated).Error; err != nil {
		t.Fatal(err)
	}
	if updated.Status != model.PipelineRunSucceeded || updated.ArtifactID == "" {
		t.Fatal("任务结果未落库", updated.Status, updated.Message)
	}
	_, output, err := artifacts.OpenDownload(ctx, updated.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	if data := readTarGzipFile(t, output, "result"); data != "generated-by-agent" {
		t.Fatal("接收的制品内容有误", data)
	}
}

func TestAgentPipelineDoesNotDispatchStartedJobAgain(t *testing.T) {
	node := model.WorkflowNode{ID: "known", Name: "已下发", Type: model.WorkflowNodeShell, Config: model.WorkflowNodeConfig{Script: "echo never", RuntimeImage: model.DefaultRuntimeImage, WorkingDirectory: ".", TimeoutSeconds: 30}}
	snapshot := workflowSnapshot{SchemaVersion: model.WorkflowSchemaVersion, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "shell", Tasks: []model.WorkflowNode{node}}}}
	service, db, _, run := newBuildExecutorTestRun(t, node, snapshot, nil)
	if err := db.Model(&run).Update("stage", "agent_running").Error; err != nil {
		t.Fatal(err)
	}
	err := service.ExecuteBuildTask(pipelineExecutionTestContext(t.Context(), run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.ID}, run.ExecutionJobID)
	if IsRetryableBuildTaskError(err) {
		t.Fatal("重启后任务不应再次派发")
	}
	var updated model.PipelineRun
	if err := db.Where("uuid = ?", run.ID).First(&updated).Error; err != nil || updated.Status != model.PipelineRunFailed {
		t.Fatal("未保留结果待核对状态", err, updated.Status)
	}
}
