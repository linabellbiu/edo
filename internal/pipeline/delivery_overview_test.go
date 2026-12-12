package pipeline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/deliverymetrics"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestRunOverviewFullWindowExecutionDedupAndScope(t *testing.T) {
	db := testutil.NewDatabase(t)
	if err := db.Create(&model.GitRepository{ID: "repo", Name: "repo", ProjectID: "p"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Application{ID: "query-application", Name: "query-app", RepositoryID: "repo", ProjectID: "p"}).Error; err != nil {
		t.Fatal(err)
	}
	s := NewService(db, nil, nil)
	now := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	w := deliverymetrics.NewWindow(now, 7)
	var rows []model.PipelineRun
	add := func(at time.Time, status model.PipelineRunStatus, execution, project string) {
		run := queryRunFixture(fmt.Sprintf("run-%d", len(rows)), at, status)
		run.ProjectID, run.ReleasePlanExecutionID = project, execution
		rows = append(rows, run)
	}
	for range 225 {
		add(w.Start.UTC(), model.PipelineRunFailed, "", "p")
	}
	add(w.Start.UTC().Add(-time.Second), model.PipelineRunFailed, "", "p")
	add(now.Add(time.Second), model.PipelineRunFailed, "", "p")
	add(now, model.PipelineRunFailed, "", "other")
	add(now, model.PipelineRunFailed, "plan", "other")
	add(now.Add(-24*time.Hour), model.PipelineRunFailed, "batch", "p")
	add(now, model.PipelineRunFailed, "batch", "p")
	add(now, model.PipelineRunFailed, "batch", "p")
	add(w.Start.AddDate(0, 0, -5), model.PipelineRunAwaitingApproval, "", "p")
	add(now, model.PipelineRunAwaitingApproval, "", "other")
	if err := db.CreateInBatches(&rows, 32).Error; err != nil {
		t.Fatal(err)
	}
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: "p", AllDepartments: true})
	result, err := s.runOverview(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Failures) != 7 || result.Failures[0].Pipeline != 225 || result.Failures[5].ReleasePlan != 0 || result.Failures[6].ReleasePlan != 1 || result.Failures[6].Pipeline != 0 || result.Pending[model.PipelineRunAwaitingApproval] != 1 {
		t.Fatalf("全量分日、范围或去重错误: %+v", result)
	}
}
