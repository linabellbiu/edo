package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"edo/internal/model"
	"gorm.io/gorm"
)

// 触发信息来自本次运行的固定字段，与有游标的真实日志分开返回。
// 不向日志接口暴露工作流配置、仓库凭据或原始事件请求。
type RunTriggerSnapshot struct {
	RunID                  string    `json:"run_id"`
	NodeID                 string    `json:"node_id"`
	Trigger                string    `json:"trigger"`
	TriggerAction          string    `json:"trigger_action,omitempty"`
	SourceBranch           string    `json:"source_branch,omitempty"`
	TargetBranch           string    `json:"target_branch,omitempty"`
	Ref                    string    `json:"ref"`
	CommitSHA              string    `json:"commit_sha"`
	CommitMessage          string    `json:"commit_message,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	CreatedBy              string    `json:"created_by,omitempty"`
	RetryOfID              string    `json:"retry_of_id,omitempty"`
	ReleasePlanExecutionID string    `json:"release_plan_execution_id,omitempty"`
	WorkflowRevision       uint64    `json:"workflow_revision,omitempty"`
	Message                string    `json:"message,omitempty"`
}

func triggerSnapshot(run *model.PipelineRun, nodeID string) *RunTriggerSnapshot {
	record := &RunTriggerSnapshot{
		RunID: run.ID, NodeID: nodeID, Trigger: run.Trigger, TriggerAction: run.TriggerAction,
		SourceBranch: run.SourceBranch, TargetBranch: run.TargetBranch,
		Ref: run.Ref, CommitSHA: run.CommitSHA, CommitMessage: run.CommitMessage,
		CreatedAt: run.CreatedAt, CreatedBy: run.CreatedBy, RetryOfID: run.RetryOfID,
		ReleasePlanExecutionID: run.ReleasePlanExecutionID, WorkflowRevision: run.WorkflowRevision,
	}
	if run.CurrentNodeID == nodeID || (run.CurrentNodeID == "" && run.Stage == string(model.WorkflowNodeTrigger)) {
		record.Message = run.Message
	}
	return record
}

// 仅在版本和运行快照落库时写入。复用制品时当前节点可能已跳到下游，始终使用代码源 ID。
func (s *Service) appendTriggerLog(ctx context.Context, tx *gorm.DB, run *model.PipelineRun, sourceID string) error {
	message := workflowNotificationTrigger(run.Trigger)
	if run.WorkflowRevision != 0 {
		message += fmt.Sprintf("，流水线版本 %d", run.WorkflowRevision)
	}
	// 提交说明和分支名由仓库提供，只在运行快照中展示，不写入终端文本。
	if sha := run.ShortCommitSHA(); sha != "" && strings.Trim(sha, "0123456789abcdefABCDEF") == "" {
		message += "，固定提交 " + sha
	}
	if run.Status == model.PipelineRunSkipped {
		message += "，后续任务已跳过"
	} else if run.ArtifactID != "" {
		message += "，沿用已有制品"
	}
	logCtx := withPipelineNodeLog(ctx, sourceID, "代码触发")
	return s.appendRunLogInTransaction(logCtx, tx, run.ID, "trigger", "info", message)
}
