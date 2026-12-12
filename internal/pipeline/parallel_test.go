package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/cicd"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

type parallelScriptRunner func(context.Context, dockerengine.ScriptContainerInput) (dockerengine.ScriptContainerResult, error)

func (f parallelScriptRunner) RunScriptContainer(ctx context.Context, in dockerengine.ScriptContainerInput) (dockerengine.ScriptContainerResult, error) {
	return f(ctx, in)
}

func parallelShell(id string) model.WorkflowNode {
	return model.WorkflowNode{ID: id, Type: model.WorkflowNodeShell, Name: id, Config: model.WorkflowNodeConfig{Script: id, RuntimeImage: model.DefaultRuntimeImage, WorkingDirectory: ".", TimeoutSeconds: 30}}
}

func TestParallelSingleTaskPhaseUpdatesParent(t *testing.T) {
	for _, tc := range []struct {
		name, suffix string
	}{
		{name: "单任务"},
		{name: "同阶段另一个任务预检失败", suffix: "；本阶段存在失败任务，其他独立任务继续执行"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			task := parallelShell("first")
			task.Name = "检查代码"
			snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "checks", Tasks: []model.WorkflowNode{task}}}}
			if tc.suffix != "" {
				snapshot.Stages[0].Tasks = append(snapshot.Stages[0].Tasks, parallelShell("invalid"))
				snapshot.TaskFailures = map[string]string{"invalid": "预检失败"}
			}
			s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
			parent, err := s.AdvanceRun(ctx, run.ID, "admin", "")
			if err != nil || parent.Stage != "queued" || parent.CurrentNodeID != task.ID {
				t.Fatalf("任务未正常排队: %+v %v", parent, err)
			}
			execution, found, err := s.loadNodeExecution(ctx, run.ID, parent.ExecutionJobID, task.ID)
			if err != nil || !found {
				t.Fatalf("无法读取当前执行任务: %v", err)
			}
			var startedAt time.Time
			for _, phase := range []struct{ stage, message string }{
				{"checkout", "正在拉取代码"},
				{"build", "正在构建镜像"},
				{"deploy", strings.Repeat("镜", 260)},
			} {
				if err := s.updateExecutionPhase(ctx, execution, phase.stage, phase.message); err != nil {
					t.Fatal(err)
				}
				var saved model.PipelineRun
				var node model.PipelineNodeRun
				if err := db.First(&saved, "uuid = ?", run.ID).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.First(&node, "pipeline_run_id = ? AND node_id = ?", run.ID, task.ID).Error; err != nil {
					t.Fatal(err)
				}
				if saved.Status != model.PipelineRunRunning || saved.Stage != phase.stage || saved.CurrentNodeID != task.ID || saved.ExecutionJobID != node.JobID || !saved.UpdatedAt.Equal(node.UpdatedAt) {
					t.Fatalf("流水线未跟随当前任务更新: %+v", saved)
				}
				if node.Stage != phase.stage || node.Message != phase.message || execution.Message != phase.message || node.StartedAt == nil || !startedAt.IsZero() && !node.StartedAt.Equal(startedAt) {
					t.Fatalf("任务进度或首次开始时间不正确: %+v", node)
				}
				startedAt = *node.StartedAt
				want := []rune("当前任务：检查代码；" + phase.message)
				if saved.Message != string(want[:min(len(want), 255-len([]rune(tc.suffix)))])+tc.suffix {
					t.Fatalf("流水线进度或失败提示不正确: %q", saved.Message)
				}
			}
		})
	}
}

func TestParallelRejectedTaskPhaseLeavesBothRecordsIntact(t *testing.T) {
	writeErr := errors.New("流水线更新失败")
	for _, tc := range []struct {
		name          string
		parent, child map[string]any
		failWrite     bool
	}{
		{name: "停止中", parent: map[string]any{"stage": stoppingStage}},
		{name: "已取消", parent: map[string]any{"status": model.PipelineRunCanceled}},
		{name: "已失败", parent: map[string]any{"status": model.PipelineRunFailed}},
		{name: "已完成", parent: map[string]any{"status": model.PipelineRunSucceeded}},
		{name: "已换任务", parent: map[string]any{"current_node_id": "next"}},
		{name: "已重新调度", parent: map[string]any{"execution_job_id": "next-job"}},
		{name: "子任务已取消", child: map[string]any{"status": model.PipelineRunCanceled}},
		{name: "父级写入出错", failWrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "checks", Tasks: []model.WorkflowNode{parallelShell("first")}}}}
			s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
			parent, err := s.AdvanceRun(ctx, run.ID, "admin", "")
			if err != nil {
				t.Fatal(err)
			}
			execution, found, err := s.loadNodeExecution(ctx, run.ID, parent.ExecutionJobID, parent.CurrentNodeID)
			if err != nil || !found {
				t.Fatalf("无法读取当前执行任务: %v", err)
			}
			if tc.parent != nil {
				if err := db.Model(parent).Updates(tc.parent).Error; err != nil {
					t.Fatal(err)
				}
			}
			if tc.child != nil {
				if err := db.Model(&model.PipelineNodeRun{}).Where("pipeline_run_id = ?", run.ID).Updates(tc.child).Error; err != nil {
					t.Fatal(err)
				}
			}
			want := ErrInvalidWorkflowTransition
			if tc.failWrite {
				want = writeErr
				const callback = "test:reject_parent_phase"
				if err := db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "pipeline_runs" {
						tx.AddError(writeErr)
					}
				}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Callback().Update().Remove(callback) })
			}
			if err := s.updateExecutionPhase(ctx, execution, "build", "迟到的进度"); !errors.Is(err, want) {
				t.Fatalf("进度更新未按预期失败: %v", err)
			}
			var saved model.PipelineRun
			var node model.PipelineNodeRun
			if err := db.First(&saved, "uuid = ?", run.ID).Error; err != nil || saved.Stage != parent.Stage || saved.Message != parent.Message || saved.Status != parent.Status {
				t.Fatalf("迟到的进度覆盖了流水线状态: %+v %v", saved, err)
			}
			if err := db.First(&node, "pipeline_run_id = ?", run.ID).Error; err != nil || node.Stage != "queued" || node.Message != "等待执行" || node.StartedAt != nil || execution.Stage != "queued" {
				t.Fatalf("迟到的进度覆盖了任务状态: %+v %v", node, err)
			}
		})
	}
}

func TestParallelManualGateRecordsCompletedMessage(t *testing.T) {
	ctx := context.Background()
	gate := model.WorkflowNode{ID: "manual", Name: "人工放行", Type: model.WorkflowNodeManual}
	snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "manual-stage", Tasks: []model.WorkflowNode{gate}}, {ID: "checks", Tasks: []model.WorkflowNode{parallelShell("after")}}}}
	s, _, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 1 || nodes[0].Status != model.PipelineRunBlocked || nodes[0].Message != "等待人工放行" {
		t.Fatalf("放行前必须保留真实等待状态: %+v %v", nodes, err)
	}
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	nodes, err = s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("放行后没有推进后续任务: %+v %v", nodes, err)
	}
	if nodes[0].Status != model.PipelineRunSucceeded || nodes[0].Stage != "completed" || nodes[0].FinishedAt == nil || nodes[0].Message != "已人工放行" {
		t.Fatalf("已完成的人工节点仍显示等待: %+v", nodes[0])
	}
}

func TestParallelTasksExecuteTogetherAndWaitForStage(t *testing.T) {
	ctx := context.Background()
	first, second, third := parallelShell("first"), parallelShell("second"), parallelShell("third")
	snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "checks", Tasks: []model.WorkflowNode{first, second}}, {ID: "next", Tasks: []model.WorkflowNode{third}}}}
	s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "immutable-source"})
	started := make(chan string, 2)
	release := make(chan struct{})
	s.scriptRunner = parallelScriptRunner(func(ctx context.Context, in dockerengine.ScriptContainerInput) (dockerengine.ScriptContainerResult, error) {
		if in.Script != "third" {
			started <- in.SourceDirectory
			select {
			case <-release:
			case <-ctx.Done():
				return dockerengine.ScriptContainerResult{}, ctx.Err()
			}
		}
		return dockerengine.ScriptContainerResult{ImageID: "sha256:" + strings.Repeat("a", 64)}, nil
	})
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("同阶段没有同时创建两个任务: %+v %v", nodes, err)
	}
	errorsCh := make(chan error, 2)
	for _, node := range nodes {
		if err := db.Model(&model.Job{}).Where("uuid = ?", node.JobID).Update("status", model.JobRunning).Error; err != nil {
			t.Fatal(err)
		}
		go func(node model.PipelineNodeRun) {
			errorsCh <- s.ExecuteBuildTask(pipelineExecutionTestContext(ctx, run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: node.NodeID}, node.JobID)
		}(node)
	}
	dirs := []string{}
	for range 2 {
		select {
		case directory := <-started:
			dirs = append(dirs, directory)
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("两个任务未能同时进入执行器，可能仍受共享工作区串行锁限制")
		}
	}
	if dirs[0] == dirs[1] {
		close(release)
		t.Fatal("并行任务共享了可变工作区")
	}
	var aggregate model.PipelineRun
	if err := db.First(&aggregate, "uuid = ?", run.ID).Error; err != nil || aggregate.Stage != "parallel" || aggregate.Message != "当前阶段有 2 个任务正在执行" {
		close(release)
		t.Fatalf("单个任务进度覆盖了并行状态: %+v %v", aggregate, err)
	}
	var count int64
	if err := db.Model(&model.PipelineNodeRun{}).Where("pipeline_run_id = ? AND node_id = ?", run.ID, third.ID).Count(&count).Error; err != nil || count != 0 {
		close(release)
		t.Fatal("当前阶段未结束就开始下一阶段")
	}
	close(release)
	for range 2 {
		if err := <-errorsCh; err != nil {
			t.Fatal(err)
		}
	}
	nodes, err = s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 3 {
		t.Fatalf("阶段结束后没有推进: %v %+v", err, nodes)
	}
	for _, node := range nodes {
		if node.NodeID == third.ID {
			if err = s.ExecuteBuildTask(pipelineExecutionTestContext(ctx, run), BuildTaskPayload{PipelineRunID: run.ID, WorkflowNodeID: third.ID}, node.JobID); err != nil {
				t.Fatal(err)
			}
		}
	}
	var final model.PipelineRun
	if err = db.First(&final, "uuid = ?", run.ID).Error; err != nil || final.Status != model.PipelineRunSucceeded {
		t.Fatalf("流水线没有按实际结果完成: %v %+v", err, final)
	}
}

func TestParallelFailureKeepsSiblingResultAndPreventsFollowingStage(t *testing.T) {
	ctx := context.Background()
	first, second, third := parallelShell("first"), parallelShell("second"), parallelShell("third")
	snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "checks", Tasks: []model.WorkflowNode{first, second}}, {ID: "next", Tasks: []model.WorkflowNode{third}}}}
	s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	failure := taskFailureState(run.ID, nodes[0].JobID, nodes[0].NodeID, model.PipelineRunRunning)
	if err = s.finishNodeFailure(ctx, failure, false, "检查没有通过", errors.New("internal failure")); err == nil {
		t.Fatal("失败没有返回错误")
	}
	other := run
	other.ExecutionJobID = nodes[1].JobID
	other.CurrentNodeID = nodes[1].NodeID
	other.NodeExecution = true
	if err = s.updateExecutionPhase(ctx, &other, "build", "正在执行独立检查"); err != nil {
		t.Fatal(err)
	}
	var aggregate model.PipelineRun
	if err = db.First(&aggregate, "uuid = ?", run.ID).Error; err != nil || aggregate.Stage != "parallel" || !strings.Contains(aggregate.Message, "存在失败任务") {
		t.Fatalf("运行中任务覆盖了同阶段的失败提示: %+v %v", aggregate, err)
	}
	if err = s.completeNodeExecution(ctx, other, second, nil, nil); err != nil {
		t.Fatalf("同阶段正常任务被失败任务阻断: %v", err)
	}
	if err = s.completeNodeExecution(ctx, other, second, nil, nil); !errors.Is(err, ErrInvalidWorkflowTransition) {
		t.Fatalf("重复结果覆盖终态: %v", err)
	}

	var final model.PipelineRun
	if err = db.First(&final, "uuid = ?", run.ID).Error; err != nil || final.Status != model.PipelineRunFailed {
		t.Fatal("失败状态丢失")
	}
	nodes, err = s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatal("失败后仍推进了后续阶段")
	}
	for _, node := range nodes {
		if node.NodeID == first.ID && node.Status != model.PipelineRunFailed || node.NodeID == second.ID && node.Status != model.PipelineRunSucceeded {
			t.Fatalf("并行任务结果未分别保留: %+v", node)
		}
	}
}

func TestParallelApprovalActsAsExecutionBarrier(t *testing.T) {
	ctx := context.Background()
	gate := model.WorkflowNode{ID: "approval", Name: "审核", Type: model.WorkflowNodeApproval}
	after := parallelShell("after")
	snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, ApprovalEnabled: true, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "deploy", Tasks: []model.WorkflowNode{gate, after}}}}
	s, _, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
	started, err := s.AdvanceRun(ctx, run.ID, "admin", "")
	if err != nil || started.Status != model.PipelineRunAwaitingApproval {
		t.Fatalf("审核屏障没有暂停: %v %+v", err, started)
	}
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 1 || nodes[0].JobID != "" {
		t.Fatal("审核前提前投递执行任务")
	}
	if _, err = s.ApproveRun(ctx, run.ID, "admin"); !errors.Is(err, ErrWorkflowSelfApproval) {
		t.Fatal("申请人可以自审")
	}
	if _, err = s.ApproveRun(ctx, run.ID, "reviewer"); err != nil {
		t.Fatal(err)
	}
	nodes, err = s.ListNodeRuns(ctx, run.ID)
	if err != nil || len(nodes) != 2 || nodes[1].JobID == "" {
		t.Fatalf("审核通过后没有自动推进: %v %+v", err, nodes)
	}
}

func TestEnvironmentRequiresTwoDifferentReviewers(t *testing.T) {
	ctx := context.Background()
	gate := model.WorkflowNode{ID: "environment-gate", Name: "环境审核", Type: model.WorkflowNodeApproval}
	after := parallelShell("after")
	policy := model.EnvironmentReleasePolicy{RequireApproval: true, ReviewerIDs: []string{"reviewer-a", "reviewer-b"}, MinimumApprovals: 2}
	snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, ApprovalEnabled: true, AuthorityID: "owner", Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{gate, after}}}, ReleasePolicies: map[string]model.EnvironmentReleasePolicy{gate.ID: policy}}
	s, _, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
	if _, err := s.AdvanceRun(ctx, run.ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApproveRun(ctx, run.ID, "outsider"); err == nil {
		t.Fatal("指定名单之外的用户可以审核")
	}
	first, err := s.ApproveRun(ctx, run.ID, "reviewer-a")
	if err != nil || first.Status != model.PipelineRunAwaitingApproval {
		t.Fatalf("人数不足时提前推进: %v", err)
	}
	if _, err = s.ApproveRun(ctx, run.ID, "reviewer-a"); err == nil {
		t.Fatal("同一审核人重复计数")
	}
	final, err := s.ApproveRun(ctx, run.ID, "reviewer-b")
	if err != nil || final.CurrentNodeID != after.ID || final.ExecutionJobID == "" {
		t.Fatalf("审核人数满足后没有推进: %v %+v", err, final)
	}
}
func TestParallelBuildArtifactSourceMustBeExplicit(t *testing.T) {
	stages := []model.WorkflowStage{{ID: "build", Tasks: []model.WorkflowNode{{ID: "one", Type: model.WorkflowNodeBuild}, {ID: "two", Type: model.WorkflowNodeBuild}}}, {ID: "deploy", Tasks: []model.WorkflowNode{{ID: "deploy", Type: model.WorkflowNodeDeploy}}}}
	if _, err := artifactSources(stages); err == nil {
		t.Fatal("并行构建没有选择制品来源仍可部署")
	}
	stages[1].Tasks[0].Config.ArtifactNodeID = "one"
	sources, err := artifactSources(stages)
	if err != nil || sources["deploy"] != "one" {
		t.Fatal("明确来源没有正确解析")
	}
	run := model.PipelineRun{ID: "run-one", CurrentNodeID: "one", NodeExecution: true, CommitSHA: strings.Repeat("a", 40)}
	one, err := executionImageTag(run)
	if err != nil {
		t.Fatal(err)
	}
	run.CurrentNodeID = "two"
	two, _ := executionImageTag(run)
	if one == two || strings.ContainsAny(one, ":/") {
		t.Fatal("并行构建镜像标签冲突或无效")
	}
}
func TestDatabaseMigrationSeparatesParallelBatches(t *testing.T) {
	before, migration, after := parallelShell("before"), parallelShell("migration"), parallelShell("after")
	migration.Config.Migration = &model.WorkflowMigrationConfig{DatabaseID: "database", Directory: "migrations"}
	batches := executionBatches([]model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{before, migration, after}}})
	if len(batches) != 3 || len(batches[1]) != 1 || batches[1][0].ID != migration.ID {
		t.Fatal("数据库变更与下游任务同时执行")
	}
}

func TestSelectedArtifactPreservesMigrationAndApproval(t *testing.T) {
	ctx := context.Background()
	build := model.WorkflowNode{ID: "build", Type: model.WorkflowNodeBuild, Name: "构建"}
	gate := model.WorkflowNode{ID: "database-review", Type: model.WorkflowNodeApproval, Name: "数据库审核"}
	migration, check := parallelShell("migration"), parallelShell("check")
	migration.Config.Migration = &model.WorkflowMigrationConfig{DatabaseID: "database", Directory: "migrations"}
	snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, ApprovalEnabled: true, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{build, gate, migration, check}}}}
	s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
	producer := model.BuildRun{ID: "selected-build", ApplicationID: run.ApplicationID, ProjectID: run.ProjectID, DepartmentID: run.DepartmentID, WorkflowNodeID: build.ID}
	selected := model.Artifact{ID: "selected-artifact", ApplicationID: run.ApplicationID, ProjectID: run.ProjectID, DepartmentID: run.DepartmentID, BuildRunID: producer.ID}
	for _, item := range []any{&producer, &selected} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&model.PipelineRun{}).Where("uuid = ?", run.ID).Updates(map[string]any{"artifact_id": "selected-artifact", "current_node_id": check.ID, "status": model.PipelineRunReady, "stage": "task_succeeded"}).Error; err != nil {
		t.Fatal(err)
	}
	started, err := s.AdvanceRun(ctx, run.ID, "admin", "")
	if err != nil || started.Status != model.PipelineRunAwaitingApproval || started.CurrentNodeID != gate.ID {
		t.Fatalf("复用制品绕过数据库审核: %v %+v", err, started)
	}
	nodes, err := s.ListNodeRuns(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		if node.NodeID == migration.ID {
			t.Fatal("审核前跳过或投递了数据库变更")
		}
		if node.NodeID == build.ID {
			deploy := model.WorkflowNode{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{ArtifactNodeID: build.ID}}
			artifactID, err := parallelUpstreamArtifact(&snapshot, deploy, map[string]model.PipelineNodeRun{build.ID: node}, selected.ID)
			if err != nil || artifactID != selected.ID {
				t.Fatalf("已有制品未保留准确构建来源: %s %v", artifactID, err)
			}
		}
	}
}

func TestReleasePolicyAddedAfterSnapshotBlocksExecution(t *testing.T) {
	node := parallelShell("migration")
	snapshot := workflowSnapshot{SchemaVersion: 1, ExecutionVersion: 2, Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger}, Stages: []model.WorkflowStage{{ID: "release", Tasks: []model.WorkflowNode{node}}}}
	s, db, _, run := newBuildExecutorTestRun(t, snapshot.Source, snapshot, map[string]string{"code.txt": "source"})
	policy := model.EnvironmentReleasePolicy{ID: "late-policy", ProjectID: run.ProjectID, DepartmentID: run.DepartmentID, EnvironmentID: "environment", Version: 1, IsActive: true}
	if err := db.Create(&policy).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.validateReleasePolicy(context.Background(), run, node, snapshot, policy.EnvironmentID); !errors.Is(err, cicd.ErrReleaseProtected) {
		t.Fatalf("运行创建后新增的保护被绕过: %v", err)
	}
}
