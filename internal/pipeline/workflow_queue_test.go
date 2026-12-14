package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/credential"
	"edo/internal/model"
	"edo/internal/repository"
)

// 使用真实阶段推进、任务出箱和停止流程，保留同阶段并行语义。
func workflowQueueFixture(t *testing.T) (*Service, *gorm.DB, func(string, bool) model.PipelineRun) {
	t.Helper()
	source := model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}
	snap := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: source, Stages: []model.WorkflowStage{{ID: "checks", Tasks: []model.WorkflowNode{parallelShell("first"), parallelShell("second")}}}}
	s, db, _, base := newBuildExecutorTestRun(t, source, snap, nil)
	for _, id := range []string{"flow-a", "flow-b"} {
		w := model.ReleaseWorkflow{ID: id, Name: id, ApplicationID: base.ApplicationID, ProjectID: base.ProjectID, DepartmentID: base.DepartmentID, Source: source, Stages: snap.Stages, CreatedBy: base.CreatedBy, UpdatedBy: base.CreatedBy, IsActive: true}
		if err := db.Create(&w).Error; err != nil {
			t.Fatal(err)
		}
	}
	return s, db, func(flow string, block bool) model.PipelineRun {
		snap.Source.Config.BlockConcurrentRuns = block
		b, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		r := base
		r.ID, r.RowID, r.WorkflowID, r.WorkflowSnapshot = uuid.NewString(), 0, flow, string(b)
		r.Status, r.Stage, r.ExecutionJobID = model.PipelineRunDetected, "trigger", ""
		if err = db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		return r
	}
}

func TestWorkflowQueueOrderAndParallelBranches(t *testing.T) {
	s, db, makeRun := workflowQueueFixture(t)
	ctx := t.Context()
	advance := func(r model.PipelineRun, stage string) {
		t.Helper()
		got, err := s.AdvanceRun(ctx, r.ID, r.CreatedBy, "")
		if err != nil || got.Stage != stage {
			t.Fatalf("期望 %s，收到 %+v %v", stage, got, err)
		}
	}
	check := func(r model.PipelineRun, stage string, n int64) {
		t.Helper()
		var saved model.PipelineRun
		if err := db.First(&saved, "uuid = ?", r.ID).Error; err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := db.Model(&model.PipelineNodeRun{}).Where("pipeline_run_id = ?", r.ID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != n || saved.Stage != stage {
			t.Fatalf("阶段 %s 节点 %d，期望 %s 节点 %d", saved.Stage, count, stage, n)
		}
	}
	a := makeRun("flow-a", true)
	later := makeRun("flow-a", true)
	b := makeRun("flow-a", true)
	c := makeRun("flow-a", true)
	advance(a, "parallel")
	advance(b, workflowWaiting)
	advance(c, workflowWaiting)
	advance(later, workflowWaiting)
	advance(b, workflowWaiting)
	advance(makeRun("flow-b", true), "parallel")
	if err := s.reconcileWorkflowQueue(ctx); err != nil {
		t.Fatal(err)
	}
	check(a, "parallel", 2)
	check(b, workflowWaiting, 0)
	if _, err := s.StopRun(ctx, c.ID, c.CreatedBy); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StopRun(ctx, a.ID, a.CreatedBy); err != nil {
		t.Fatal(err)
	}
	advance(later, workflowWaiting)
	for range 2 {
		if err := s.reconcileWorkflowQueue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	check(b, "parallel", 2)
	check(c, "canceled", 0)
	check(later, workflowWaiting, 0)
	if err := db.Model(&b).Updates(map[string]any{"stage": "approval", "status": model.PipelineRunAwaitingApproval}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileWorkflowQueue(ctx); err != nil {
		t.Fatal(err)
	}
	check(later, workflowWaiting, 0)
	if err := db.Model(&b).Updates(map[string]any{"stage": "failed", "status": model.PipelineRunFailed}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.reconcileWorkflowQueue(ctx); err != nil {
		t.Fatal(err)
	}
	check(later, "parallel", 2)
}

// 不注册任何构建机，业务层即可决定是否创建执行任务。
func TestWorkflowQueueBeforeBuildDispatch(t *testing.T) {
	ctx := t.Context()
	s, db, secrets, repositoryID := newPipelineTestService(t)
	commit := strings.Repeat("a", 40)
	s.repositories = repository.NewService(db, secrets, credential.NewService(db, secrets), pipelineRefLister{refs: repository.RefResult{Branches: []repository.GitRef{{Name: "main", SHA: commit}}}})
	app := createManualRunTestApplication(t, s, db, repositoryID, "workflow_queue")
	first, err := s.GetWorkflow(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateApplicationWorkflow(ctx, app.ID, "admin", WorkflowCreateInput{Name: "other", Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	source := first.Workflow.Source
	source.Config.BlockConcurrentRuns = true
	for _, w := range []*model.ReleaseWorkflow{first.Workflow, second.Workflow} {
		saved, err := s.SaveApplicationWorkflow(ctx, app.ID, w.ID, "admin", WorkflowInput{SchemaVersion: model.WorkflowSchemaVersion, Name: w.Name, Revision: w.Revision, Activate: true, Source: source, Stages: first.Workflow.Stages})
		if err != nil || !saved.Workflow.Source.Config.BlockConcurrentRuns {
			t.Fatalf("保存阻塞策略失败 %v", err)
		}
	}
	trigger := func(flow string) *model.PipelineRun {
		t.Helper()
		r, err := s.PrepareWorkflowRun(ctx, app.ID, flow, "admin")
		if err != nil {
			t.Fatal(err)
		}
		actual, err := s.ExecuteRun(ctx, r.ID, "admin", "refs/heads/main", commit, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return actual
	}
	a := trigger(first.Workflow.ID)
	waiting := trigger(first.Workflow.ID)
	b := trigger(second.Workflow.ID)
	if a.Stage != "queued" || b.Stage != "queued" || a.ExecutionJobID == b.ExecutionJobID || waiting.Stage != workflowWaiting || waiting.ExecutionJobID != "" {
		t.Fatalf("同一流水线或无关流水线调度不正确 %s %s %s", a.Stage, waiting.Stage, b.Stage)
	}
	assertPipelineBuildJob(t, db, a.ExecutionJobID)
	assertPipelineBuildJob(t, db, b.ExecutionJobID)
	var count int64
	if err = db.Model(&model.Job{}).Where("kind = ?", "pipeline.build").Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("实际投递了 %d 个构建任务 %v", count, err)
	}
	if _, err = s.StopRun(ctx, a.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	if err = s.reconcileWorkflowQueue(ctx); err != nil {
		t.Fatal(err)
	}
	next, err := s.FindRun(ctx, waiting.ID)
	if err != nil || next.Stage != "queued" {
		t.Fatalf("前一运行停止后未继续 %v", err)
	}
	assertPipelineBuildJob(t, db, next.ExecutionJobID)
}

func TestWorkflowConcurrentAdmission(t *testing.T) {
	for _, block := range []bool{false, true} {
		s, db, create := workflowQueueFixture(t)
		runs := []model.PipelineRun{create("flow-a", block), create("flow-a", block)}
		ctx := context.Background()
		var wg sync.WaitGroup
		for _, run := range runs {
			wg.Go(func() {
				if _, err := s.AdvanceRun(ctx, run.ID, run.CreatedBy, ""); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		var count int64
		if err := db.Model(&model.PipelineRun{}).Where("workflow_id = ? AND stage = ?", "flow-a", "parallel").Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if (block && count != 1) || (!block && count != 2) {
			t.Fatalf("阻塞 %v，实际启动 %d", block, count)
		}
	}
}
