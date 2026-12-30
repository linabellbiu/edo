package pipeline

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/repository"
	"edo/internal/testutil"
)

func runPipelineQueues(t *testing.T, s *Service) {
	t.Helper()
	queues := database.NewQueueEvents()
	cfg := testutil.DatabaseConfig(t, s.db)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() {
		if err := queues.Listen(ctx, cfg.DSN, s.logger); err != nil {
			t.Error(err)
		}
	})
	workers.Go(func() { s.RunWorkflowQueue(ctx, queues.Workflows) })
	workers.Go(func() { s.RunReleasePlanExecutionReconciler(ctx, queues.Releases) })
	t.Cleanup(func() { cancel(); workers.Wait() })
	select {
	case <-queues.Outbox:
	case <-time.After(5 * time.Second):
		t.Fatal("流水线队列监听未就绪")
	}
}

func awaitQueueState(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("未按提交事件推进队列")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWorkflowQueueResumesAfterPredecessorStops(t *testing.T) {
	s, db, create := workflowQueueFixture(t)
	a, b := create("flow-a", true), create("flow-a", true)
	ctx := t.Context()
	for _, run := range []model.PipelineRun{a, b} {
		if _, err := s.AdvanceRun(ctx, run.ID, run.CreatedBy, ""); err != nil {
			t.Fatal(err)
		}
	}
	runPipelineQueues(t, s)
	if _, err := s.StopRun(ctx, a.ID, a.CreatedBy); err != nil {
		t.Fatal(err)
	}
	awaitQueueState(t, func() bool {
		var run model.PipelineRun
		if err := db.First(&run, "uuid = ?", b.ID).Error; err != nil {
			t.Fatal(err)
		}
		return run.Stage == "parallel"
	})
}

func TestReleaseQueueReactsToExecutionAndRunCommits(t *testing.T) {
	s, db, secrets, repositoryID := newPipelineTestService(t)
	app := createReleasePlanExecutionTestApplication(t, s, db, repositoryID, "queue_release")
	sha := strings.Repeat("a", 40)
	setReleasePlanExecutionTestRefs(s, db, secrets, sha)
	plan := createReleasePlanExecutionTestPlan(t, s, []releasePlanExecutionTestApplication{app})
	runPipelineQueues(t, s)
	execution, err := s.CreateReleasePlanExecution(t.Context(), plan.ID, "admin", releasePlanExecutionTestInput(plan, "queue-request", sha, app))
	if err != nil {
		t.Fatal(err)
	}
	awaitQueueState(t, func() bool {
		var run model.PipelineRun
		if err := db.First(&run, "uuid = ?", execution.Items[0].PipelineRunID).Error; err != nil {
			t.Fatal(err)
		}
		return run.Status != model.PipelineRunBlocked
	})
	markReleasePlanExecutionRuns(t, db, execution.Items, model.PipelineRunSucceeded)
	awaitQueueState(t, func() bool {
		result, err := s.FindReleasePlanExecution(t.Context(), execution.ID)
		if err != nil {
			t.Fatal(err)
		}
		return result.Status == model.ReleasePlanExecutionSucceeded
	})
}

type watcherRefs struct{ calls atomic.Int32 }

func (l *watcherRefs) ListRefs(context.Context, model.GitRepository, string) (repository.RefResult, error) {
	sha := "first-commit"
	if l.calls.Add(1) > 1 {
		sha = "second-commit"
	}
	return repository.RefResult{Branches: []repository.GitRef{{Name: "main", SHA: sha}}}, nil
}

func TestRepositoryWatcherQueueReschedulesOnRuleChanges(t *testing.T) {
	// 用空库验证配置变更触发器和实际调度链路。
	t.Setenv("EDO_TEST_POSTGRES_TEMPLATE", "")
	s, db, secrets, repositoryID := newPipelineTestService(t)
	refs := new(watcherRefs)
	s.repositories = repository.NewService(db, secrets, credential.NewService(db, secrets), refs)
	app := createManualRunTestApplication(t, s, db, repositoryID, "watcher_test")
	configure := func(event string) {
		t.Helper()
		app.Workflow.IsActive = true
		app.Workflow.Source.Config.Events = []string{event}
		if err := db.Model(app.Workflow).Select("is_active", "source").Updates(app.Workflow).Error; err != nil {
			t.Fatal(err)
		}
	}
	configure("manual")
	if err := db.Model(app).Update("poll_interval_seconds", 60).Error; err != nil {
		t.Fatal(err)
	}
	var scans atomic.Int32
	if err := db.Callback().Query().After("gorm:query").Register("pipeline:test_watcher", func(tx *gorm.DB) {
		if tx.Statement.Table == "applications" && strings.Contains(tx.Statement.SQL.String(), "jsonb_exists_any") {
			scans.Add(1)
		}
	}); err != nil {
		t.Fatal(err)
	}
	queues := database.NewQueueEvents()
	cfg := testutil.DatabaseConfig(t, db)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() {
		if err := queues.Listen(ctx, cfg.DSN, s.logger); err != nil {
			t.Error(err)
		}
	})
	workers.Go(func() { s.RunWatcher(ctx, queues.Repositories) })
	defer func() { cancel(); workers.Wait() }()
	awaitQueueState(t, func() bool { return scans.Load() == 1 })
	if next := s.pollApplication(ctx, app.ID); !next.IsZero() || refs.calls.Load() != 0 {
		t.Fatal("仅手动触发的应用不应检查 Git")
	}
	configure("push")
	awaitQueueState(t, func() bool {
		var stored model.Application
		if err := db.First(&stored, "uuid = ?", app.ID).Error; err != nil {
			t.Fatal(err)
		}
		return stored.LastCheckedAt != nil && refs.calls.Load() == 1
	})
	if err := db.Model(app).Update("poll_interval_seconds", 3).Error; err != nil {
		t.Fatal(err)
	}
	awaitQueueState(t, func() bool { return refs.calls.Load() >= 2 })
	awaitQueueState(t, func() bool {
		var count int64
		if err := db.Model(&model.PipelineRun{}).Where("application_id = ? AND commit_sha = ?", app.ID, "second-commit").Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		return count == 1
	})
	if n := scans.Load(); n != 3 {
		t.Fatalf("只应在启动、切换规则和调整间隔时重读计划，实际 %d 次", n)
	}
	configure("manual")
	awaitQueueState(t, func() bool { return scans.Load() == 4 })
	time.Sleep(3200 * time.Millisecond)
	if refs.calls.Load() != 2 || scans.Load() != 4 {
		t.Fatalf("撤销自动规则后仍有请求，Git %d 次，计划查询 %d 次", refs.calls.Load(), scans.Load())
	}
}

func TestRepositoryWatcherSchedulesOnlyEnabledSourcesInApplicationScope(t *testing.T) {
	s, db, _, repositoryID := newPipelineTestService(t)
	app := createManualRunTestApplication(t, s, db, repositoryID, "watch_scope")
	workflow := app.Workflow
	check := func(want bool) {
		t.Helper()
		if err := db.Model(workflow).Select("source", "is_active", "department_id").Updates(workflow).Error; err != nil {
			t.Fatal(err)
		}
		schedule, err := s.repositorySchedule(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := schedule[app.ID]; ok != want {
			t.Fatalf("应用调度状态为 %t，期望 %t", ok, want)
		}
	}
	workflow.IsActive = true
	workflow.Source.Config.Events = []string{"tag"}
	check(true)
	workflow.Source.Config.Events = []string{"pr"}
	check(true)
	workflow.Source.Disabled = true
	check(false)
	workflow.Source.Disabled, workflow.IsActive = false, false
	check(false)
	workflow.IsActive, workflow.DepartmentID = true, "different-department"
	check(false)
	if due := s.pollApplication(t.Context(), app.ID); !due.IsZero() {
		t.Fatal("过期计划仍处理其他部门的规则")
	}
}

func TestRepositoryCheckQueueWakesForStatusAndRetries(t *testing.T) {
	t.Setenv("EDO_TEST_POSTGRES_TEMPLATE", "")
	s, db, secrets, repositoryID := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin")
	app, err := s.CreateApplication(t.Context(), "admin", ApplicationInput{Name: "check_queue", RepositoryID: repositoryID})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") == "" {
			t.Error("未收到带认证的回写")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	value := "unit-test-queue-status-api"
	token, err := credential.NewService(db, secrets).Create(applicationTokenContext("admin"), "admin", credential.Input{
		Scope: model.GitCredentialPersonal, Name: "queue-test", Provider: model.GitProviderGitea, AuthType: model.GitAuthToken, Secret: &value,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.GitRepository{}).Where("uuid = ?", repositoryID).Updates(map[string]any{
		"clone_url": server.URL + "/team/app.git", "provider": model.GitProviderGitea, "api_credential_id": token.ID, "allow_insecure_http": true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	queues := database.NewQueueEvents()
	cfg := testutil.DatabaseConfig(t, db)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() {
		if err := queues.Listen(ctx, cfg.DSN, s.logger); err != nil {
			t.Error(err)
		}
	})
	workers.Go(func() { s.RunRepositoryChecks(ctx, queues.RepositoryChecks) })
	defer func() { cancel(); workers.Wait() }()
	select {
	case <-queues.Outbox:
	case <-time.After(5 * time.Second):
		t.Fatal("回写队列未启动")
	}
	run := model.PipelineRun{ID: "check-run", ApplicationID: app.ID, WorkflowID: app.Workflows[0].ID, Status: model.PipelineRunRunning, StatusWriteback: true, CommitSHA: strings.Repeat("a", 40)}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&run).Error; err != nil {
			return err
		}
		return tx.Create(&model.PipelineRunRepository{ID: run.ID, PipelineRunID: run.ID, RepositoryID: repositoryID}).Error
	}); err != nil {
		t.Fatal(err)
	}
	delivery := func(state, status string, attempts int) bool {
		var n int64
		if err := db.Model(&model.RepositoryCheckDelivery{}).
			Where("pipeline_run_id = ? AND state = ? AND status = ? AND attempts = ?", run.ID, state, status, attempts).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	awaitQueueState(t, func() bool { return delivery("pending", "pending", 1) })
	earlier := time.Now().Add(500 * time.Millisecond)
	if err := db.Model(&model.RepositoryCheckDelivery{}).Where("pipeline_run_id = ?", run.ID).Update("next_attempt_at", earlier).Error; err != nil {
		t.Fatal(err)
	}
	awaitQueueState(t, func() bool { return delivery("pending", "delivered", 2) })
	if time.Now().Before(earlier) {
		t.Fatal("仓库状态未到重试时间就已回写")
	}
	if err := db.Model(&run).Update("status", model.PipelineRunSucceeded).Error; err != nil {
		t.Fatal(err)
	}
	awaitQueueState(t, func() bool { return delivery("success", "delivered", 1) })
	if calls.Load() != 3 {
		t.Fatalf("重复回写仓库检查结果，共 %d 次", calls.Load())
	}
}
