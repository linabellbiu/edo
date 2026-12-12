package pipeline

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"edo/internal/deliverymetrics"
	"edo/internal/model"
)

type FailureDay struct {
	Date        string `json:"date"`
	Pipeline    int64  `json:"pipeline"`
	ReleasePlan int64  `json:"release_plan"`
}

type RunOverview struct {
	Pending  map[model.PipelineRunStatus]int64  `json:"pending"`
	First    map[model.PipelineRunStatus]string `json:"first"`
	Failures []FailureDay                       `json:"failures"`
}

// RunOverview 沿用运行记录的应用可见范围。待处理不限制创建日期，失败按执行批次去重。
func (s *Service) RunOverview(ctx context.Context, window deliverymetrics.Window) (RunOverview, error) {
	reader, err := s.applicationReadContext(ctx, "pipeline_run.read")
	if err != nil {
		return RunOverview{}, err
	}
	return s.runOverview(reader, window)
}

func (s *Service) runOverview(ctx context.Context, window deliverymetrics.Window) (RunOverview, error) {
	db := s.db.WithContext(ctx)
	runs := func() *gorm.DB {
		return visibleApplicationRows(ctx, db.Model(&model.PipelineRun{}), "pipeline_runs", "pipeline_runs.application_id")
	}
	fail := func(err error) (RunOverview, error) {
		slog.Default().ErrorContext(ctx, "统计流水线运行失败", "operation", "run_overview", "days", window.Days, "err", err)
		return RunOverview{}, ErrRunQueryFailed
	}
	var pending []struct {
		Status model.PipelineRunStatus
		Total  int64
		RunID  string
	}
	states := []model.PipelineRunStatus{model.PipelineRunAwaitingApproval, model.PipelineRunDetected, model.PipelineRunReady, model.PipelineRunBlocked, model.PipelineRunRunning}
	groups := runs().Select("status, COUNT(*) AS total, MIN(id) AS first_id").Where("status IN ?", states).Group("status")
	if err := db.Table("(?) AS totals", groups).Joins("JOIN pipeline_runs AS selected ON selected.id = totals.first_id").
		Select("totals.status, totals.total, selected.uuid AS run_id").Find(&pending).Error; err != nil {
		return fail(err)
	}
	result := RunOverview{Pending: make(map[model.PipelineRunStatus]int64), First: make(map[model.PipelineRunStatus]string), Failures: make([]FailureDay, window.Days)}
	for _, row := range pending {
		result.Pending[row.Status] = row.Total
		result.First[row.Status] = row.RunID
	}
	dates := make(map[string]*FailureDay, window.Days)
	for i := range result.Failures {
		day := &result.Failures[i]
		day.Date = window.Start.AddDate(0, 0, i).Format(time.DateOnly)
		dates[day.Date] = day
	}
	failed := func() *gorm.DB {
		return window.Range(runs().Where("status = ?", model.PipelineRunFailed))
	}
	// 执行批次跨天失败时只计在最后一天，数据库端分组避免读取全部运行记录。
	executions := failed().Where("release_plan_execution_id <> ''").
		Select("MAX(" + deliverymetrics.DaySQL(db) + ") AS day_key").Group("release_plan_execution_id")
	var counts []struct {
		DayKey string
		Total  int64
	}
	if err := db.Table("(?) AS execution_failures", executions).
		Select("day_key, COUNT(*) AS total").Group("day_key").Find(&counts).Error; err != nil {
		return fail(err)
	}
	for _, row := range counts {
		if day := dates[row.DayKey]; day != nil {
			day.ReleasePlan = row.Total
		}
	}
	if err := failed().Where("release_plan_execution_id = '' OR release_plan_execution_id IS NULL").
		Select(deliverymetrics.DaySQL(db) + " AS day_key, COUNT(*) AS total").Group("day_key").Find(&counts).Error; err != nil {
		return fail(err)
	}
	for _, row := range counts {
		if day := dates[row.DayKey]; day != nil {
			day.Pipeline = row.Total
		}
	}
	return result, nil
}
