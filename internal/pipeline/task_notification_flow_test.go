package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"edo/internal/credential"
	"edo/internal/model"
	"edo/internal/notification"
	"edo/internal/repository"
)

type notificationFlowGit struct{ pipelineRefLister }

func (notificationFlowGit) CommitMessage(context.Context, model.GitRepository, string, string, string) (string, error) {
	return "验证并行任务通知", nil
}

type taskWebhookRecorder struct {
	received []model.Notification
}

func (r *taskWebhookRecorder) Do(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var payload model.Notification
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if req.Method != http.MethodPost || req.URL.String() != "https://notify.example.test/pipeline" ||
		payload.ID == "" || req.Header.Get("Idempotency-Key") != payload.ID {
		return nil, errors.New("任务通知请求目标或幂等键不正确")
	}
	r.received = append(r.received, payload)
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
}

func TestParallelTaskNotificationsOnSuccessfulRelease(t *testing.T) {
	checkParallelTaskNotifications(t, false)
}

func TestParallelTaskNotificationsOnLintFailure(t *testing.T) {
	checkParallelTaskNotifications(t, true)
}

// 通过手动选版启动流水线，模拟执行器回报和 Webhook 接收端，实际经过任务调度、通知入队与投递。
func checkParallelTaskNotifications(t *testing.T, failLint bool) {
	t.Helper()
	ctx := t.Context()
	s, db, secrets, repoID := newPipelineTestService(t)
	commit := strings.Repeat("abcd", 10)
	git := notificationFlowGit{}
	git.refs.Branches = []repository.GitRef{{Name: "main", SHA: commit}}
	s.repositories = repository.NewService(db, secrets, credential.NewService(db, secrets), git)
	app := createManualRunTestApplication(t, s, db, repoID, "review_parallel")
	webhook := &taskWebhookRecorder{}
	notifier := notification.NewService(db, secrets, webhook, 4)
	s.ConfigureNotifications(notifier)
	endpoint := "https://notify.example.test/pipeline"
	channel, err := notifier.CreateChannel(ctx, "admin", notification.ChannelInput{
		Name: "任务通知验收", Type: model.NotificationChannelWebhook, Endpoint: &endpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 同一规则标识在不同节点上应独立去重。
	withRule := func(node model.WorkflowNode, name string) model.WorkflowNode {
		node.Name = name
		node.Config.Notifications = []model.WorkflowNotificationRule{{
			ID: "result", ChannelID: channel.ID, OnSuccess: true, OnFailure: node.Type != model.WorkflowNodeTrigger,
			Title:   "{{task.name}} {{task.status}}",
			Message: "{{application.name}}/{{workflow.name}} {{git.ref}} {{git.commit}} {{git.message}} {{run.trigger}} {{run.id}}",
		}}
		return node
	}
	flow := app.Workflow
	source := withRule(flow.Source, "代码源")
	stages := []model.WorkflowStage{
		{ID: "checks", Name: "代码检查", Tasks: []model.WorkflowNode{
			withRule(parallelShell("lint"), "GoLint"), withRule(parallelShell("test"), "Go 单元测试"), withRule(parallelShell("fmt"), "Go 格式检查"),
		}},
		{ID: "build", Name: "构建", Tasks: []model.WorkflowNode{withRule(flow.Stages[0].Tasks[0], "镜像构建")}},
		{ID: "release", Name: "部署", Tasks: []model.WorkflowNode{withRule(flow.Stages[2].Tasks[2], "Docker 容器部署")}},
	}
	saved, err := s.SaveWorkflow(ctx, app.ID, "admin", WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: "Go 并行检查与发布", Revision: flow.Revision,
		Activate: true, Source: source, Stages: stages,
	})
	if err != nil || !saved.Valid {
		t.Fatalf("保存带通知的流水线失败 %v %v", saved, err)
	}
	run, err := s.PrepareRun(ctx, app.ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&model.Notification{}).Where("source_id = ?", run.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("尚未选版就发出了通知 %d %v", count, err)
	}
	run, err = s.ExecuteRun(ctx, run.ID, "admin", "refs/heads/main", commit, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := parseWorkflowSnapshot(run)
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range snapshot.Stages {
		var pending []model.PipelineNodeRun
		if err := db.Where("pipeline_run_id = ? AND status = ?", run.ID, model.PipelineRunRunning).Order("id").Find(&pending).Error; err != nil || len(pending) != len(stage.Tasks) {
			t.Fatalf("阶段 %s 的并行任务数量错误 %d %v", stage.Name, len(pending), err)
		}
		for index, node := range stage.Tasks {
			jobID := pending[index].JobID
			current, found, err := s.loadNodeExecution(ctx, run.ID, jobID, node.ID)
			if err != nil || !found {
				t.Fatalf("任务 %s 未调度 %v", node.Name, err)
			}
			if failLint && node.ID == "lint" {
				failure := taskFailureState(run.ID, jobID, node.ID, model.PipelineRunRunning)
				if err := s.finishNodeFailure(ctx, failure, false, "静态检查不通过", errors.New("unused function")); err == nil {
					t.Fatal("静态检查失败后应停止下游阶段")
				}
				continue
			}
			var product *model.Artifact
			if node.Type == model.WorkflowNodeBuild {
				product = &model.Artifact{ID: "image", ImageRef: "review_parallel:v1"}
			}
			if err := s.completeNodeExecution(ctx, *current, node, product, nil); err != nil {
				t.Fatalf("完成任务 %s 失败 %v", node.Name, err)
			}
		}
		if failLint {
			break
		}
	}
	expected := map[string]model.NotificationSeverity{
		"代码源 成功": model.NotificationInfo, "Go 单元测试 成功": model.NotificationInfo, "Go 格式检查 成功": model.NotificationInfo,
	}
	status := model.PipelineRunSucceeded
	if failLint {
		expected["GoLint 失败"] = model.NotificationCritical
		status = model.PipelineRunFailed
	} else {
		expected["GoLint 成功"] = model.NotificationInfo
		expected["镜像构建 成功"] = model.NotificationInfo
		expected["Docker 容器部署 成功"] = model.NotificationInfo
	}
	final, err := s.FindRun(ctx, run.ID)
	if err != nil || final.Status != status {
		t.Fatalf("流水线未按任务结果结束 %v %v", final, err)
	}
	if err := db.Model(&model.PipelineNodeRun{}).Where("pipeline_run_id = ?", run.ID).Count(&count).Error; err != nil || count != int64(len(expected)-1) {
		t.Fatalf("实际调度任务数与执行路径不符 %d %v", count, err)
	}
	var rows []model.Notification
	if err := db.Where("source_id = ?", run.ID).Order("id").Find(&rows).Error; err != nil || len(rows) != len(expected) {
		t.Fatalf("应有 %d 条任务通知，实际 %d 条 %v", len(expected), len(rows), err)
	}
	message := "review_parallel/Go 并行检查与发布 branch: main " + commit[:12] + " 验证并行任务通知 手动执行 " + run.ID
	for _, row := range rows {
		if row.Status != model.NotificationQueued || row.ChannelID != channel.ID || row.JobID == "" || row.ProjectID != run.ProjectID {
			t.Fatalf("任务通知未正确入队 %s", row.Title)
		}
		for range 2 {
			if err := notifier.Dispatch(ctx, row.ID, row.JobID); err != nil {
				t.Fatalf("投递通知 %s 失败 %v", row.Title, err)
			}
		}
	}
	if len(webhook.received) != len(expected) {
		t.Fatalf("重复消费导致发送次数不正确 %d", len(webhook.received))
	}
	if err := db.Model(&model.Notification{}).Where("source_id = ? AND status = ? AND sent_at IS NOT NULL", run.ID, model.NotificationSucceeded).Count(&count).Error; err != nil || count != int64(len(expected)) {
		t.Fatalf("成功投递的记录数不正确 %d %v", count, err)
	}
	for i, payload := range webhook.received {
		if severity, ok := expected[payload.Title]; !ok || severity != payload.Severity || payload.Message != message ||
			payload.Source != "pipeline_task" || payload.SourceID != run.ID || payload.ID != rows[i].ID {
			t.Fatalf("收到错误或重复的任务通知 %q %q %q", payload.Title, payload.Message, payload.Severity)
		}
		t.Logf("%s %s", payload.Title, payload.Severity)
		delete(expected, payload.Title)
	}
}
