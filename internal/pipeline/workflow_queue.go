package pipeline

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
)

const workflowWaiting = "workflow_waiting"

// 只有第一次进入执行的运行参与排队。手动选版占位和发布计划未放行的项目不占队列。
func workflowEntry(run *model.PipelineRun) bool {
	return run.Stage == workflowWaiting || run.Stage == string(model.WorkflowNodeTrigger) ||
		(run.Stage == "task_succeeded" && run.ArtifactID != "" && run.ExecutionJobID == "")
}

// 排队时 updated_at 记录进入队列的时间，重查不刷新时间。同一时刻以数据库行号定序。
// 审核、人工放行、停止中均占用流水线，串行范围不延伸到同一应用的其他流水线。
const earlierWorkflowRun = `EXISTS (SELECT 1 FROM pipeline_runs AS other
 WHERE other.project_id = pipeline_runs.project_id AND other.application_id = pipeline_runs.application_id
 AND other.workflow_id = pipeline_runs.workflow_id AND other.id <> pipeline_runs.id
 AND other.status IN ?
 AND (other.stage <> ? OR pipeline_runs.stage <> ? OR other.updated_at < pipeline_runs.updated_at
      OR (other.updated_at = pipeline_runs.updated_at AND other.id < pipeline_runs.id)))`

func workflowPredecessors(query *gorm.DB, waiting bool) *gorm.DB {
	condition := earlierWorkflowRun
	if !waiting {
		condition = "NOT " + condition
	}
	return query.Where(condition, []model.PipelineRunStatus{model.PipelineRunRunning, model.PipelineRunAwaitingApproval}, workflowWaiting, workflowWaiting)
}

func (s *Service) queueBehindWorkflow(tx *gorm.DB, current, out *model.PipelineRun) (bool, error) {
	var count int64
	if err := workflowPredecessors(tx.Model(&model.PipelineRun{}).Where("uuid = ?", current.ID), true).Count(&count).Error; err != nil {
		return false, err
	}
	if count == 0 {
		return false, nil
	}
	if current.Stage == workflowWaiting {
		*out = *current
		return true, nil
	}
	current.Status, current.Stage = model.PipelineRunRunning, workflowWaiting
	current.Message = "等待同一流水线的前一次运行结束"
	return true, saveParallelRun(tx, current, out, time.Now().UTC())
}

// 直接从运行记录恢复各流水线队首，等待期间不创建节点、后台任务或构建机预留。
func (s *Service) reconcileWorkflowQueue(ctx context.Context) error {
	// 一次通知可能合并多个项目的提交，按游标取完可执行的队首，不能只处理前 64 条。
	const batchSize = 64
	var cursor model.PipelineRun
	var retry error
	for {
		var heads []model.PipelineRun
		query := s.db.WithContext(ctx).Where("status = ? AND stage = ?", model.PipelineRunRunning, workflowWaiting)
		if cursor.RowID != 0 {
			query = query.Where("(updated_at, id) > (?, ?)", cursor.UpdatedAt, cursor.RowID)
		}
		if err := workflowPredecessors(query, false).
			Select("id", "uuid", "project_id", "department_id", "application_id", "workflow_id", "created_by", "status", "stage", "current_node_id", "updated_at").
			Order("updated_at, id").Limit(batchSize).Find(&heads).Error; err != nil {
			s.logger.ErrorContext(ctx, "读取流水线排队记录失败", "operation", "workflow_queue_list", "err", err)
			return err
		}
		if err := s.resumeWorkflowHeads(ctx, heads); err != nil {
			retry = err
		}
		if len(heads) < batchSize {
			return retry
		}
		cursor = heads[len(heads)-1]
	}
}

func (s *Service) resumeWorkflowHeads(ctx context.Context, heads []model.PipelineRun) error {
	var retry error
	for _, run := range heads {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		scope := database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: run.ProjectID, DepartmentID: run.DepartmentID})
		_, _, err := s.advanceRunIfCurrent(scope, run, run.CreatedBy, "")
		if err == nil || ctx.Err() != nil {
			continue
		}
		s.logger.ErrorContext(ctx, "恢复排队流水线失败", "operation", "workflow_queue_resume", "pipeline_run_id", run.ID, "workflow_id", run.WorkflowID, "err", err)
		// 权限已撤销或快照失效时结束当前队首。其余暂时性故障保留排队顺序。
		if errors.Is(err, cicd.ErrExecutionAuthorization) || errors.Is(err, ErrInvalidWorkflow) || errors.Is(err, ErrPipelineExecutionConfig) {
			result := s.db.WithContext(scope).Model(&model.PipelineRun{}).
				Where("uuid = ? AND status = ? AND stage = ? AND updated_at = ?", run.ID, run.Status, workflowWaiting, run.UpdatedAt).
				Updates(map[string]any{"status": model.PipelineRunFailed, "stage": "failed", "message": "执行授权或流水线配置已失效，请检查后重新执行"})
			if result.Error != nil {
				s.logger.ErrorContext(ctx, "记录流水线排队失败结果出错", "operation", "workflow_queue_fail", "pipeline_run_id", run.ID, "err", result.Error)
				retry = result.Error
			} else if result.RowsAffected == 1 {
				s.realtime.Changed(scope, "pipeline_runs", run.ID)
			}
		} else {
			retry = err
		}
	}
	return retry
}

func (s *Service) RunWorkflowQueue(ctx context.Context, wake database.QueueSignal) {
	wake.Run(ctx, func() (time.Time, error) {
		return time.Time{}, s.reconcileWorkflowQueue(ctx)
	})
}
