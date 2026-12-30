package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/model"
)

var (
	ErrInvalidRunQuery = errors.New("运行记录筛选条件无效，请检查状态、时间和分页")
	ErrRunQueryFailed  = errors.New("查询运行记录失败，请稍后重试")
)

type RunQueryOptions struct {
	ApplicationID          string
	ApplicationIDs         []string
	WorkflowID             string
	StatusGroup            string
	ReleasePlanExecutionID string
	Status                 model.PipelineRunStatus
	From                   *time.Time
	To                     *time.Time
	Order                  string
	Page                   int
	PageSize               int
}

type RunQueryResult struct {
	Runs     []model.PipelineRun `json:"pipeline_runs"`
	Total    int64               `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
}

func (s *Service) latestWorkflowRunIDs(ctx context.Context, applicationIDs, workflowIDs []string) *gorm.DB {
	db := s.db.WithContext(ctx)
	query := visibleApplicationRows(ctx, db.Model(&model.PipelineRun{}), "pipeline_runs.application_id")
	if len(applicationIDs) > 0 {
		query = query.Where("pipeline_runs.application_id IN ?", applicationIDs)
	}
	if len(workflowIDs) > 0 {
		query = query.Where("pipeline_runs.workflow_id IN ?", workflowIDs)
	}
	return query.Select("MAX(id)").Group("project_id, department_id, application_id, workflow_id")
}

type WorkflowCommit struct {
	RowID         uint64 `json:"row_id" gorm:"column:id"`
	ProjectID     string `json:"project_id"`
	ApplicationID string `json:"application_id"`
	WorkflowID    string `json:"workflow_id"`
	CommitMessage string `json:"commit_message,omitempty"`
}

// 流水线目录只读最近一次执行的提交说明，避免加载整个执行图和任务明细。
func (s *Service) LatestWorkflowCommits(ctx context.Context, workflowIDs ...string) ([]WorkflowCommit, error) {
	reader, err := s.applicationReadContext(ctx, "pipeline_run.read")
	if err != nil {
		return nil, err
	}
	return s.latestWorkflowCommits(reader, workflowIDs...)
}

func (s *Service) latestWorkflowCommits(ctx context.Context, workflowIDs ...string) ([]WorkflowCommit, error) {
	var commits []WorkflowCommit
	err := s.db.WithContext(ctx).Model(&model.PipelineRun{}).
		Select("id, project_id, application_id, workflow_id, commit_message").
		Where("id IN (?)", s.latestWorkflowRunIDs(ctx, nil, workflowIDs)).Find(&commits).Error
	if err != nil {
		slog.Default().ErrorContext(ctx, "查询流水线最近提交说明失败", "operation", "latest_workflow_commits", "err", err)
		return nil, ErrRunQueryFailed
	}
	return commits, nil
}

// 应用列表按运行从新到旧补充完整提交说明，整批额外正文不超过 1 MiB。
const latestRunMessageBudget = 1 << 20

// LatestWorkflowRuns 给应用列表返回各流水线最近一次执行，其他流水线的运行数量不影响结果。
func (s *Service) LatestWorkflowRuns(ctx context.Context, applicationIDs ...string) ([]model.PipelineRun, error) {
	db := s.db.WithContext(ctx)
	latest := s.latestWorkflowRunIDs(ctx, applicationIDs, nil)
	var runs []model.PipelineRun
	err := pipelineRunQuery(visibleApplicationRows(ctx, db, "pipeline_runs.application_id")).Where("id IN (?)", latest).Order("id DESC").Find(&runs).Error
	if err == nil {
		err = s.enrichPipelineRuns(ctx, runs, latestRunMessageBudget)
	}
	if err != nil {
		slog.Default().ErrorContext(ctx, "读取各流水线最近运行失败", "operation", "latest_workflow_runs", "err", err)
		return nil, ErrRunQueryFailed
	}
	return runs, nil
}

// QueryRuns 先按状态和创建时间筛选，再按自增行号排序、分页。
func (s *Service) QueryRuns(ctx context.Context, options RunQueryOptions) (RunQueryResult, error) {
	logger := s.logger
	if logger == nil {
		logger = slog.Default()
	}
	options.Status = model.PipelineRunStatus(strings.TrimSpace(string(options.Status)))
	options.ReleasePlanExecutionID = strings.TrimSpace(options.ReleasePlanExecutionID)
	options.ApplicationID = strings.TrimSpace(options.ApplicationID)
	options.WorkflowID = strings.TrimSpace(options.WorkflowID)
	options.StatusGroup = strings.TrimSpace(options.StatusGroup)
	options.Order = strings.TrimSpace(options.Order)
	if options.Order == "" {
		options.Order = "desc"
	}
	if options.Page == 0 {
		options.Page = 1
	}
	if options.PageSize == 0 {
		options.PageSize = 50
	}
	invalidField := ""
	if len(options.ReleasePlanExecutionID) > 36 {
		invalidField = "release_plan_execution_id"
	}
	if len(options.ApplicationID) > 36 || len(options.WorkflowID) > 36 {
		invalidField = "workflow"
	}
	if options.StatusGroup != "" && options.StatusGroup != "active" && options.StatusGroup != "finished" {
		invalidField = "status_group"
	}
	switch options.Status {
	case "", model.PipelineRunDetected, model.PipelineRunReady, model.PipelineRunBlocked,
		model.PipelineRunAwaitingApproval, model.PipelineRunRunning, model.PipelineRunSucceeded,
		model.PipelineRunFailed, model.PipelineRunSkipped, model.PipelineRunCanceled:
	default:
		invalidField = "status"
	}
	if options.Order != "asc" && options.Order != "desc" {
		invalidField = "order"
	}
	if options.Page < 1 || options.PageSize < 1 || options.PageSize > 200 ||
		options.Page-1 > int(^uint(0)>>1)/options.PageSize {
		invalidField = "page"
	}
	if options.From != nil && options.From.IsZero() || options.To != nil && options.To.IsZero() ||
		options.From != nil && options.To != nil && !options.From.Before(*options.To) {
		invalidField = "time"
	}
	if invalidField != "" {
		logger.WarnContext(ctx, "流水线运行筛选参数无效", "operation", "pipeline_run_query", "field", invalidField, "err", ErrInvalidRunQuery)
		return RunQueryResult{}, ErrInvalidRunQuery
	}

	query := visibleApplicationRows(ctx, s.db.WithContext(ctx).Model(&model.PipelineRun{}), "pipeline_runs.application_id")
	if options.ApplicationID != "" {
		query = query.Where("application_id = ?", options.ApplicationID)
	}
	if len(options.ApplicationIDs) > 0 {
		query = query.Where("pipeline_runs.application_id IN ?", options.ApplicationIDs)
	}
	if options.WorkflowID != "" {
		query = query.Where("workflow_id = ?", options.WorkflowID)
	}
	finished := []model.PipelineRunStatus{model.PipelineRunSucceeded, model.PipelineRunFailed, model.PipelineRunSkipped, model.PipelineRunCanceled}
	if options.StatusGroup == "finished" {
		query = query.Where("status IN ?", finished)
	} else if options.StatusGroup == "active" {
		query = query.Where("status IN ?", []model.PipelineRunStatus{model.PipelineRunDetected, model.PipelineRunReady, model.PipelineRunBlocked, model.PipelineRunAwaitingApproval, model.PipelineRunRunning})
	}
	if options.ReleasePlanExecutionID != "" {
		query = query.Where("release_plan_execution_id = ?", options.ReleasePlanExecutionID)
	}
	if options.Status != "" {
		query = query.Where("status = ?", options.Status)
	}
	if options.From != nil {
		query = query.Where("created_at >= ?", options.From.UTC())
	}
	if options.To != nil {
		query = query.Where("created_at < ?", options.To.UTC())
	}
	result := RunQueryResult{Runs: make([]model.PipelineRun, 0), Page: options.Page, PageSize: options.PageSize}
	if err := query.Session(&gorm.Session{}).Count(&result.Total).Error; err != nil {
		logger.ErrorContext(ctx, "统计流水线运行失败", "operation", "pipeline_run_count", "err", err)
		return RunQueryResult{}, ErrRunQueryFailed
	}
	desc := options.Order == "desc"
	if err := pipelineRunQuery(query.Session(&gorm.Session{})).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Desc: desc}).
		Offset((options.Page - 1) * options.PageSize).Limit(options.PageSize).Find(&result.Runs).Error; err != nil {
		logger.ErrorContext(ctx, "查询流水线运行失败", "operation", "pipeline_run_query", "page", options.Page, "page_size", options.PageSize, "err", err)
		return RunQueryResult{}, ErrRunQueryFailed
	}
	if err := s.enrichPipelineRuns(ctx, result.Runs, 0); err != nil {
		logger.ErrorContext(ctx, "读取流水线运行关联信息失败", "operation", "pipeline_run_enrich", "err", err)
		return RunQueryResult{}, ErrRunQueryFailed
	}
	return result, nil
}
