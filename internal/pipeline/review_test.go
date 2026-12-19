package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"edo/internal/cicd"
	"edo/internal/model"
)

func TestReviewRunBindsDecisionToCurrentGate(t *testing.T) {
	ctx := context.Background()
	first := model.WorkflowNode{ID: "first", Type: model.WorkflowNodeApproval, Name: "提测"}
	second := model.WorkflowNode{ID: "second", Type: model.WorkflowNodeApproval, Name: "发布"}
	snapshot := workflowSnapshot{
		SchemaVersion: 1, ExecutionVersion: 2, ApprovalEnabled: true, AuthorityID: "owner",
		Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger},
		Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{first, second, parallelShell("after")}}},
		ReleasePolicies: map[string]model.EnvironmentReleasePolicy{
			second.ID: {RequireApproval: true, ReviewerIDs: []string{"a", "b"}, MinimumApprovals: 2},
		},
	}
	s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, nil)
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.ApproveRunAtNode(ctx, run.ID, "a", first.ID)
	if err != nil || waiting.Status != model.PipelineRunAwaitingApproval || waiting.CurrentNodeID != second.ID {
		t.Fatalf("未进入第二关审核: %+v err=%v", waiting, err)
	}
	if _, err := s.ApproveRunAtNode(ctx, run.ID, "a", first.ID); !errors.Is(err, ErrInvalidWorkflowTransition) {
		t.Fatalf("过期审批进入了新节点: %v", err)
	}
	if _, err := s.RejectRun(ctx, run.ID, "b", first.ID); !errors.Is(err, ErrInvalidWorkflowTransition) {
		t.Fatalf("过期驳回进入了新节点: %v", err)
	}
	if _, err := s.RejectRun(ctx, run.ID, "owner", second.ID); !errors.Is(err, ErrWorkflowSelfApproval) {
		t.Fatalf("执行授权人能自审: %v", err)
	}
	if _, err := s.RejectRun(ctx, run.ID, "outsider", second.ID); !errors.Is(err, cicd.ErrReleaseProtected) {
		t.Fatalf("名单外审核人能驳回: %v", err)
	}
	if _, err := s.ApproveRunAtNode(ctx, run.ID, "a", second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RejectRun(ctx, run.ID, "a", second.ID); !errors.Is(err, ErrInvalidWorkflowTransition) {
		t.Fatalf("已通过者能重复表决: %v", err)
	}
	rejected, err := s.RejectRun(ctx, run.ID, "b", second.ID)
	if err != nil || rejected.Status != model.PipelineRunFailed || rejected.Stage != "rejected" || rejected.Message != "审批已驳回" ||
		rejected.ApprovedBy != nil || rejected.ApprovedAt != nil {
		t.Fatalf("驳回状态错误: %+v err=%v", rejected, err)
	}
	if _, err := s.ApproveRun(ctx, run.ID, "b"); !errors.Is(err, ErrInvalidWorkflowTransition) {
		t.Fatalf("驳回后仍能通过: %v", err)
	}
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); !errors.Is(err, ErrInvalidWorkflowTransition) {
		t.Fatalf("驳回后仍能执行: %v", err)
	}
	var votes int64
	if err := db.Model(&model.PipelineRunApproval{}).Where("pipeline_run_id = ? AND node_id = ?", run.ID, second.ID).Count(&votes).Error; err != nil || votes != 1 {
		t.Fatalf("驳回更改了通过票数: count=%d err=%v", votes, err)
	}
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 2 || nodes[0].Status != model.PipelineRunSucceeded || nodes[1].Status != model.PipelineRunFailed ||
		nodes[1].FinishedAt == nil || nodes[1].Stage != "rejected" {
		t.Fatalf("节点结果或后续调度错误: %+v err=%v", nodes, err)
	}
	logs, _, err := s.ListNodeRunLogs(ctx, run.ID, second.ID, 0, 5)
	if err != nil || len(logs) == 0 || !strings.Contains(logs[len(logs)-1].Message, rejected.Message) {
		t.Fatalf("缺少驳回日志: %+v err=%v", logs, err)
	}
}

func TestConcurrentApprovalAndRejectionHaveOneOutcome(t *testing.T) {
	ctx := context.Background()
	gate := model.WorkflowNode{ID: "review", Type: model.WorkflowNodeApproval, Name: "发布审核"}
	snapshot := workflowSnapshot{
		SchemaVersion: 1, ExecutionVersion: 2, ApprovalEnabled: true,
		Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger},
		Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{gate, parallelShell("after")}}},
	}
	s, _, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, nil)
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	approved, rejected := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := s.ApproveRunAtNode(ctx, run.ID, "reviewer-a", gate.ID)
		approved <- err
	}()
	go func() {
		_, err := s.RejectRun(ctx, run.ID, "reviewer-b", gate.ID)
		rejected <- err
	}()
	approveErr, rejectErr := <-approved, <-rejected
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if approveErr == nil && errors.Is(rejectErr, ErrInvalidWorkflowTransition) &&
		len(nodes) == 2 && nodes[0].Status == model.PipelineRunSucceeded && nodes[1].JobID != "" {
		return
	}
	if rejectErr == nil && errors.Is(approveErr, ErrInvalidWorkflowTransition) &&
		len(nodes) == 1 && nodes[0].Stage == "rejected" {
		return
	}
	t.Fatalf("并发审核结果不一致: approve=%v reject=%v nodes=%+v", approveErr, rejectErr, nodes)
}

func startSequentialReviewPlan(t *testing.T) (*Service, *model.ReleasePlanExecution, model.ReleasePlanExecutionItem, model.ReleasePlanExecutionItem) {
	t.Helper()
	ctx := context.Background()
	s, db, secrets, repo := newPipelineTestService(t)
	first := createReleasePlanExecutionTestApplication(t, s, db, repo, "review_first")
	second := createReleasePlanExecutionTestApplication(t, s, db, repo, "review_second")
	plan := createReleasePlanExecutionTestPlan(t, s, []releasePlanExecutionTestApplication{first, second})
	plan, err := s.UpdateReleaseGroup(ctx, plan.ID, plan.Groups[0].ID, ReleaseGroupInput{
		Name: "串行审核", Mode: model.ReleaseGroupSequential, FailurePolicy: model.ReleaseGroupStopOnFailure,
		ApplicationIDs: []string{first.applicationID, second.applicationID},
	})
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 40)
	setReleasePlanExecutionTestRefs(s, db, secrets, commit)
	app, err := s.FindApplication(ctx, first.applicationID)
	if err != nil {
		t.Fatal(err)
	}
	stored := createPreviousManualArtifact(t, db, app, commit)
	input := releasePlanExecutionTestInput(plan, "review-stop", commit, first, second)
	input.Selections[0].Ref, input.Selections[0].CommitSHA, input.Selections[0].ArtifactID = "", "", stored.ID
	execution, err := s.CreateReleasePlanExecution(ctx, plan.ID, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	execution, err = s.ReconcileReleasePlanExecution(ctx, execution.ID)
	if err != nil {
		t.Fatal(err)
	}
	firstItem := releasePlanExecutionItemForApplication(t, execution.Items, first.applicationID)
	secondItem := releasePlanExecutionItemForApplication(t, execution.Items, second.applicationID)
	return s, execution, firstItem, secondItem
}

func TestReleasePlanReviewRejectionSkipsPendingApplication(t *testing.T) {
	ctx := context.Background()
	s, execution, firstItem, secondItem := startSequentialReviewPlan(t)
	if _, err := s.RejectRun(ctx, firstItem.PipelineRunID, "reviewer", "approval"); err != nil {
		t.Fatal(err)
	}
	ended, err := s.ReconcileReleasePlanExecution(ctx, execution.ID)
	if err != nil || ended.Status != model.ReleasePlanExecutionFailed || ended.FinishedAt == nil {
		t.Fatalf("驳回后计划未结束: %+v err=%v", ended, err)
	}
	firstItem = releasePlanExecutionItemForApplication(t, ended.Items, firstItem.ApplicationID)
	secondItem = releasePlanExecutionItemForApplication(t, ended.Items, secondItem.ApplicationID)
	if firstItem.Status != model.ReleasePlanExecutionItemFailed || firstItem.Message != "审批已驳回" ||
		secondItem.Status != model.ReleasePlanExecutionItemSkipped {
		t.Fatalf("计划项结果错误: %+v", ended.Items)
	}
	skipped, err := s.FindRun(ctx, secondItem.PipelineRunID)
	if err != nil || skipped.Status != model.PipelineRunSkipped || skipped.ExecutionJobID != "" || skipped.Message != secondItem.Message {
		t.Fatalf("未执行应用状态错误: %+v err=%v", skipped, err)
	}
}

func TestReleasePlanReviewStopCancelsOnlyActiveApplication(t *testing.T) {
	ctx := context.Background()
	s, execution, first, second := startSequentialReviewPlan(t)
	waiting, err := s.ReconcileReleasePlanExecution(ctx, execution.ID)
	if err != nil {
		t.Fatal(err)
	}
	if item := releasePlanExecutionItemForApplication(t, waiting.Items, first.ApplicationID); item.Message != "等待其他成员审核" {
		t.Fatalf("审核期间显示状态错误: %+v", item)
	}
	if _, err := s.StopRun(ctx, first.PipelineRunID, "admin"); err != nil {
		t.Fatal(err)
	}
	ended, err := s.ReconcileReleasePlanExecution(ctx, execution.ID)
	if err != nil || ended.Status != model.ReleasePlanExecutionFailed {
		t.Fatalf("停止后计划未结束: %+v err=%v", ended, err)
	}
	first = releasePlanExecutionItemForApplication(t, ended.Items, first.ApplicationID)
	second = releasePlanExecutionItemForApplication(t, ended.Items, second.ApplicationID)
	if first.Status != model.ReleasePlanExecutionItemCanceled || second.Status != model.ReleasePlanExecutionItemSkipped ||
		!strings.Contains(second.Message, "取消") {
		t.Fatalf("取消和跳过混淆: %+v", ended.Items)
	}
}
