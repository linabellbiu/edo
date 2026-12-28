package pipeline

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"edo/internal/model"
	"edo/internal/notification"
)

func parallelNotificationRun(t *testing.T, tasks ...model.WorkflowNode) (*Service, *gorm.DB, model.PipelineRun) {
	t.Helper()
	for i := range tasks {
		tasks[i].Config.Notifications = append(tasks[i].Config.Notifications, model.WorkflowNotificationRule{
			ID: "result", ChannelID: "review-channel", OnSuccess: true, OnFailure: true,
			Title: "{{task.name}} {{task.status}}", Message: "{{detail}}",
		})
	}
	snapshot := workflowSnapshot{
		SchemaVersion: model.WorkflowSchemaVersion, ExecutionVersion: 2,
		Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger},
		Stages: []model.WorkflowStage{{ID: "release", Tasks: tasks}},
	}
	s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, nil)
	channel := model.NotificationChannel{ID: "review-channel", Name: "测试通知", Type: model.NotificationChannelWebhook, IsActive: true, ProjectID: run.ProjectID, DepartmentID: run.DepartmentID}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatal(err)
	}
	s.ConfigureNotifications(notification.NewService(db, s.secrets, nil, 3))
	if _, err := s.AdvanceRun(t.Context(), run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	return s, db, run
}

func parallelNotifications(t *testing.T, db *gorm.DB, runID string) []model.Notification {
	t.Helper()
	var items []model.Notification
	if err := db.Where("source_id = ?", runID).Order("id").Find(&items).Error; err != nil {
		t.Fatal(err)
	}
	return items
}

func TestParallelGateNotificationsAfterCommit(t *testing.T) {
	ctx := t.Context()
	s, db, run := parallelNotificationRun(t,
		model.WorkflowNode{ID: "approval", Name: "上线审核", Type: model.WorkflowNodeApproval},
		model.WorkflowNode{ID: "manual", Name: "手动放行", Type: model.WorkflowNodeManual},
		parallelShell("after"),
	)
	if len(parallelNotifications(t, db, run.ID)) != 0 {
		t.Fatal("等待审核时不应通知")
	}
	if _, err := s.ApproveRun(ctx, run.ID, "reviewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", "invalid-target"); !errors.Is(err, ErrInvalidWorkflowTransition) {
		t.Fatalf("错误目标没有回滚放行: %v", err)
	}
	items := parallelNotifications(t, db, run.ID)
	if len(items) != 1 || items[0].Title != "上线审核 成功" || items[0].Message != "审核已通过" {
		t.Fatalf("审批通知缺失或放行回滚后误发通知: %+v", items)
	}
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	items = parallelNotifications(t, db, run.ID)
	if len(items) != 2 || items[1].Title != "手动放行 成功" || items[1].Message != "已人工放行" {
		t.Fatalf("放行通知不正确: %+v", items)
	}
}

func TestParallelRejectedGateNotification(t *testing.T) {
	s, db, run := parallelNotificationRun(t, model.WorkflowNode{ID: "approval", Name: "部署审核", Type: model.WorkflowNodeApproval})
	if _, err := s.RejectRun(t.Context(), run.ID, "reviewer", "approval"); err != nil {
		t.Fatal(err)
	}
	items := parallelNotifications(t, db, run.ID)
	if len(items) != 1 || items[0].Title != "部署审核 失败" || items[0].Message != rejectedRunMessage || items[0].Severity != model.NotificationCritical {
		t.Fatalf("驳回通知不正确: %+v", items)
	}
}

func TestParallelInterruptedNotificationTransaction(t *testing.T) {
	ctx := t.Context()
	s, db, run := parallelNotificationRun(t, parallelShell("lint"), parallelShell("test"))
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("获取并行任务失败: %v", err)
	}
	interrupt := func(node model.PipelineNodeRun, rollback error) error {
		var job model.Job
		if err := db.First(&job, "uuid = ?", node.JobID).Error; err != nil {
			t.Fatal(err)
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := s.HandleTerminalTaskFailure(ctx, tx, job, "worker_crash", "内部故障信息"); err != nil {
				return err
			}
			return rollback
		})
	}
	rollback := errors.New("模拟外层事务回滚")
	if err := interrupt(nodes[0], rollback); !errors.Is(err, rollback) || len(parallelNotifications(t, db, run.ID)) != 0 {
		t.Fatalf("回滚后不应保留通知: %v", err)
	}
	if err := interrupt(nodes[0], nil); err != nil {
		t.Fatal(err)
	}
	if err := interrupt(nodes[0], nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("stage", stoppingStage).Error; err != nil {
		t.Fatal(err)
	}
	if err := interrupt(nodes[1], nil); err != nil {
		t.Fatal(err)
	}
	items := parallelNotifications(t, db, run.ID)
	if len(items) != 1 || items[0].Title != nodes[0].Name+" 失败" || items[0].Message != "任务执行中断，请重新执行流水线" || items[0].JobID == "" {
		t.Fatalf("中断、重复回调和取消后应只保留一条失败通知: %+v", items)
	}
}

func TestParallelInterruptedNotificationChannelFailure(t *testing.T) {
	task := parallelShell("lint")
	task.Config.Notifications = []model.WorkflowNotificationRule{{
		ID: "removed", ChannelID: "removed-channel", OnFailure: true,
		Title: "任务通知", Message: "{{detail}}",
	}}
	s, db, run := parallelNotificationRun(t, task)
	nodes, err := s.ListNodeRuns(t.Context(), run.ID)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("获取任务失败: %v", err)
	}
	var job model.Job
	if err := db.First(&job, "uuid = ?", nodes[0].JobID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return s.HandleTerminalTaskFailure(t.Context(), tx, job, "worker_crash", "内部故障信息")
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&run, "uuid = ?", run.ID).Error; err != nil || run.Status != model.PipelineRunFailed {
		t.Fatalf("渠道失效不应影响中断状态: %s, %v", run.Status, err)
	}
	var warning model.PipelineRunLog
	if err := db.First(&warning, "pipeline_run_id = ? AND node_id = ? AND stage = ? AND level = ?", run.ID, task.ID, "notification", "warning").Error; err != nil {
		t.Fatalf("缺少当前任务的渠道失效警告: %v", err)
	}
	if items := parallelNotifications(t, db, run.ID); len(items) != 1 || items[0].ChannelID != "review-channel" {
		t.Fatalf("有效渠道没有独立入队: %+v", items)
	}
}
