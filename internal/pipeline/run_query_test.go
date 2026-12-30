package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestQueryRunsFiltersBeforePaginationAndKeepsStableIDOrder(t *testing.T) {
	db := testutil.NewDatabase(t)
	service := NewService(db, nil, nil)
	service.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	base := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	if err := db.Create(&model.GitRepository{ID: "query-repository", Name: "query-repository"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Application{ID: "query-application", Name: "query-app", RepositoryID: "query-repository", CreatedAt: base, UpdatedAt: base}).Error; err != nil {
		t.Fatal(err)
	}
	runs := []model.PipelineRun{
		queryRunFixture("00000000-0000-4000-8000-000000000009", base.Add(-time.Second), model.PipelineRunFailed),
		queryRunFixture("00000000-0000-4000-8000-000000000003", base, model.PipelineRunFailed),
		queryRunFixture("00000000-0000-4000-8000-000000000004", base, model.PipelineRunFailed),
		queryRunFixture("00000000-0000-4000-8000-000000000000", base.Add(-24*time.Hour), model.PipelineRunSucceeded),
		queryRunFixture("00000000-0000-4000-8000-000000000001", base.Add(2*time.Hour), model.PipelineRunFailed),
	}
	runs[1].CurrentNodeID = "build"
	runs[1].WorkflowSnapshot = `{"schema_version":1,"source":{"id":"source","name":"代码源"},"stages":[{"id":"stage","name":"构建","tasks":[{"id":"build","name":"镜像构建","type":"build"}]}]}`
	if err := db.Create(&runs).Error; err != nil {
		t.Fatal(err)
	}
	from := base.In(time.FixedZone("东八区", 8*60*60))
	to := base.Add(2 * time.Hour)
	options := RunQueryOptions{Status: model.PipelineRunFailed, From: &from, To: &to, PageSize: 1}
	first, err := service.QueryRuns(context.Background(), options)
	if err != nil || first.Total != 2 || first.Page != 1 || first.PageSize != 1 || len(first.Runs) != 1 || first.Runs[0].ID != runs[2].ID {
		t.Fatalf("筛选应包含开始时刻、排除结束时刻，并在分页前统计: result=%+v err=%v", first, err)
	}
	options.Page = 2
	second, err := service.QueryRuns(context.Background(), options)
	if err != nil || second.Total != 2 || len(second.Runs) != 1 || second.Runs[0].ID != runs[1].ID {
		t.Fatalf("同一创建时刻的跨页记录不能重复或遗漏: result=%+v err=%v", second, err)
	}
	if second.Runs[0].CurrentNodeName != "镜像构建" || second.Runs[0].ExecutionGraph == nil {
		t.Fatal("筛选查询遗漏运行图及当前任务信息")
	}
	options.Page = 3
	empty, err := service.QueryRuns(context.Background(), options)
	if err != nil || empty.Total != 2 || empty.Runs == nil || len(empty.Runs) != 0 {
		t.Fatalf("超出末页应返回空数组并保留筛选总数: result=%+v err=%v", empty, err)
	}

	for _, test := range []struct {
		order string
		want  []string
	}{
		{"", []string{runs[4].ID, runs[3].ID, runs[2].ID, runs[1].ID, runs[0].ID}},
		{"asc", []string{runs[0].ID, runs[1].ID, runs[2].ID, runs[3].ID, runs[4].ID}},
	} {
		result, err := service.QueryRuns(context.Background(), RunQueryOptions{Order: test.order})
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, len(result.Runs))
		for index := range result.Runs {
			got[index] = result.Runs[index].ID
		}
		if !slices.Equal(got, test.want) {
			t.Fatalf("自增行号排序不能被随机 UUID 顺序替代: order=%q got=%v want=%v", test.order, got, test.want)
		}
	}
	result, err := service.QueryRuns(context.Background(), RunQueryOptions{Status: model.PipelineRunSucceeded})
	if err != nil || result.Total != 1 || len(result.Runs) != 1 || result.Runs[0].ID != runs[3].ID {
		t.Fatalf("成功状态筛选错误: result=%+v err=%v", result, err)
	}
}

func TestQueryRunsMatchesExactReleaseExecution(t *testing.T) {
	db := testutil.NewDatabase(t)
	service := NewService(db, nil, nil)
	base := time.Now().UTC()
	for _, value := range []any{&model.GitRepository{ID: "query-repository", Name: "query-repository"}, &model.Application{ID: "query-application", Name: "query-app", RepositoryID: "query-repository", CreatedAt: base, UpdatedAt: base}} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	records := []model.PipelineRun{queryRunFixture("run-a", base, model.PipelineRunFailed), queryRunFixture("run-b", base, model.PipelineRunSucceeded), queryRunFixture("run-c", base, model.PipelineRunFailed)}
	records[0].ReleasePlanExecutionID = "execution-a"
	records[1].ReleasePlanExecutionID = "execution-a"
	records[2].ReleasePlanExecutionID = "execution-b"
	other := queryRunFixture("other-run", base, model.PipelineRunSucceeded)
	other.ApplicationID = "other-application"
	if err := db.Create(&model.Application{ID: other.ApplicationID, Name: "other-app", RepositoryID: "query-repository", CreatedAt: base, UpdatedAt: base}).Error; err != nil {
		t.Fatal(err)
	}
	records = append(records, other)
	if err := db.Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	result, err := service.QueryRuns(context.Background(), RunQueryOptions{ReleasePlanExecutionID: "execution-a"})
	if err != nil || result.Total != 2 || len(result.Runs) != 2 || result.Runs[0].ID != "run-b" || result.Runs[1].ID != "run-a" {
		t.Fatalf("同次发布的完整运行列表匹配错误: %+v %v", result, err)
	}
	result, err = service.QueryRuns(context.Background(), RunQueryOptions{ApplicationIDs: []string{"query-application"}, PageSize: 1})
	if err != nil || result.Total != 3 || len(result.Runs) != 1 || result.Runs[0].ID != "run-c" {
		t.Fatalf("应先按当前页应用筛选再分页，保留同次发布的历史运行: %+v %v", result, err)
	}
}

func TestQueryRunsPreservesDepartmentAndProjectScope(t *testing.T) {
	db := testutil.NewDatabase(t)
	service := NewService(db, nil, nil)
	base := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	if err := db.Create(&model.GitRepository{ID: "query-repository", Name: "query-repository"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Application{ID: "query-application", Name: "query-app", RepositoryID: "query-repository", CreatedAt: base, UpdatedAt: base}).Error; err != nil {
		t.Fatal(err)
	}
	runs := []model.PipelineRun{
		queryRunFixture("scope-visible", base, model.PipelineRunFailed),
		queryRunFixture("scope-other-project", base.Add(time.Hour), model.PipelineRunFailed),
		queryRunFixture("scope-other-department", base.Add(2*time.Hour), model.PipelineRunFailed),
	}
	runs[0].DepartmentID, runs[0].ProjectID = "department-a", "project-a"
	runs[1].DepartmentID, runs[1].ProjectID = "department-a", "project-b"
	runs[2].DepartmentID, runs[2].ProjectID = "department-b", "project-a"
	if err := db.Create(&runs).Error; err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
			UserID: "query-user", DepartmentID: run.DepartmentID, ProjectID: run.ProjectID,
		})
		result, err := service.QueryRuns(ctx, RunQueryOptions{Status: model.PipelineRunFailed, PageSize: 1})
		if err != nil || result.Total != 1 || len(result.Runs) != 1 || result.Runs[0].ID != run.ID {
			t.Fatalf("列表和总数都必须使用当前部门及项目: result=%+v want=%s err=%v", result, run.ID, err)
		}
	}
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
		UserID: "query-user", DepartmentID: "department-a", ProjectID: "empty-project",
	})
	result, err := service.QueryRuns(ctx, RunQueryOptions{})
	if err != nil || result.Total != 0 || len(result.Runs) != 0 {
		t.Fatalf("空项目不能泄漏其他项目运行或总数: result=%+v err=%v", result, err)
	}
}

func TestQueryRunsRejectsInvalidFiltersAndHidesDatabaseErrors(t *testing.T) {
	service := &Service{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	from := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	to := from.Add(-time.Hour)
	for _, options := range []RunQueryOptions{
		{Status: "failed' OR 1=1"}, {Order: "desc; DROP TABLE pipeline_runs"}, {Order: "random"},
		{Page: -1}, {PageSize: -1}, {PageSize: 201}, {Page: int(^uint(0) >> 1), PageSize: 200},
		{From: &from, To: &to}, {From: &from, To: &from}, {From: new(time.Time)},
		{ApplicationID: strings.Repeat("a", 37)}, {WorkflowID: strings.Repeat("b", 37)}, {StatusGroup: "unknown"},
	} {
		if _, err := service.QueryRuns(context.Background(), options); !errors.Is(err, ErrInvalidRunQuery) {
			t.Fatalf("无效筛选条件未在查询前拒绝: options=%+v err=%v", options, err)
		}
	}
	db := testutil.NewDatabase(t)
	service.db = db
	if err := db.Migrator().DropTable(&model.PipelineRun{}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.QueryRuns(context.Background(), RunQueryOptions{}); !errors.Is(err, ErrRunQueryFailed) || err.Error() != "查询运行记录失败，请稍后重试" {
		t.Fatalf("数据库细节不得进入查询错误: %v", err)
	}
}

func TestQueryWorkflowRunsKeepsCurrentAndFiftyFinishedRecords(t *testing.T) {
	db := testutil.NewDatabase(t)
	service := NewService(db, nil, nil)
	base := time.Now().UTC()
	for _, value := range []any{&model.GitRepository{ID: "query-repository", Name: "query-repository"}, &model.Application{ID: "query-application", Name: "query-app", RepositoryID: "query-repository"}, &model.Application{ID: "other-app", Name: "other-app", RepositoryID: "query-repository"}} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	active := queryRunFixture("old-active", base.Add(-24*time.Hour), model.PipelineRunRunning)
	active.WorkflowID = "selected-workflow"
	if err := db.Create(&active).Error; err != nil {
		t.Fatal(err)
	}
	var records []model.PipelineRun
	for i := range 65 {
		run := queryRunFixture(fmt.Sprintf("history-%02d", i), base, model.PipelineRunSucceeded)
		run.WorkflowID = "selected-workflow"
		records = append(records, run)
	}
	other := queryRunFixture("other-workflow", base, model.PipelineRunSucceeded)
	other.WorkflowID = "other-workflow"
	records = append(records, other)
	other.ID, other.ApplicationID, other.WorkflowID = "other-app", "other-app", "selected-workflow"
	records = append(records, other)
	if err := db.Create(&records).Error; err != nil {
		t.Fatal(err)
	}
	options := RunQueryOptions{ApplicationID: "query-application", WorkflowID: "selected-workflow", StatusGroup: "finished", PageSize: 50}
	history, err := service.QueryRuns(context.Background(), options)
	if err != nil || history.Total != 65 || len(history.Runs) != 50 || history.Runs[0].ID != "history-64" || history.Runs[49].ID != "history-15" {
		t.Fatalf("历史必须先按应用和流水线筛选，再取最新 50 条: result=%+v err=%v", history, err)
	}
	options.StatusGroup = "active"
	current, err := service.QueryRuns(context.Background(), options)
	if err != nil || current.Total != 1 || len(current.Runs) != 1 || current.Runs[0].ID != active.ID {
		t.Fatalf("运行中的旧记录不能被最新历史分页挤掉: result=%+v err=%v", current, err)
	}
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: "reader", DepartmentID: "other-department", ProjectID: "other-project"})
	isolated, err := service.QueryRuns(ctx, options)
	if err != nil || isolated.Total != 0 || len(isolated.Runs) != 0 {
		t.Fatalf("应用和流水线筛选不能绕过项目范围: %+v %v", isolated, err)
	}
}

func TestLatestWorkflowRunsIncludesQuietWorkflowOutsideProjectPage(t *testing.T) {
	db := testutil.NewDatabase(t)
	service := NewService(db, nil, nil)
	now := time.Now().UTC()
	repo := model.GitRepository{ID: "latest-repo", Name: "latest-repo"}
	app := model.Application{ID: "query-application", Name: "latest_app", RepositoryID: repo.ID}
	for _, value := range []any{&repo, &app} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	old := queryRunFixture("quiet-run", now, model.PipelineRunFailed)
	old.WorkflowID = "quiet"
	runs := []model.PipelineRun{old}
	for i := 0; i < 205; i++ {
		row := queryRunFixture(fmt.Sprintf("busy-%d", i), now, model.PipelineRunSucceeded)
		row.WorkflowID = "busy"
		runs = append(runs, row)
	}
	if err := db.CreateInBatches(runs, 20).Error; err != nil {
		t.Fatal(err)
	}
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: app.ProjectID, DepartmentID: app.DepartmentID})
	got, err := service.LatestWorkflowRuns(ctx)
	if err != nil || len(got) != 2 || got[0].ID != "busy-204" || got[1].ID != old.ID {
		t.Fatalf("每条流水线应保留最新运行: %d %v", len(got), err)
	}
	if rows, err := service.LatestWorkflowRuns(ctx, "another-application"); err != nil || len(rows) != 0 {
		t.Fatalf("页外应用应被过滤: %d %v", len(rows), err)
	}
	if rows, err := service.LatestWorkflowRuns(ctx, app.ID); err != nil || len(rows) != 2 {
		t.Fatalf("当前应用的两条流水线都应返回: %d %v", len(rows), err)
	}
	if rows, err := service.latestWorkflowCommits(ctx, old.WorkflowID); err != nil || len(rows) != 1 || rows[0].WorkflowID != old.WorkflowID {
		t.Fatalf("只应读取当前流水线的提交: %d %v", len(rows), err)
	}
	ctx = database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: "other-project", DepartmentID: app.DepartmentID})
	if rows, err := service.latestWorkflowCommits(ctx, old.WorkflowID); err != nil || len(rows) != 0 {
		t.Fatalf("指定流水线不能越过项目范围: %d %v", len(rows), err)
	}
	if rows, err := service.LatestWorkflowRuns(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("项目范围错误: %d %v", len(rows), err)
	}
}

func queryRunFixture(id string, created time.Time, status model.PipelineRunStatus) model.PipelineRun {
	return model.PipelineRun{
		ID: id, ApplicationID: "query-application", Trigger: "manual", Ref: "refs/heads/main",
		CommitSHA: "aabbccdd", Status: status, Stage: "build", CreatedAt: created, UpdatedAt: created,
	}
}
