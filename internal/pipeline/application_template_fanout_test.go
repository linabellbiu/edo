package pipeline

import (
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"edo/internal/config"
	"edo/internal/credential"
	"edo/internal/model"
	"edo/internal/repository"
)

func TestSharedTemplateIndependentGitApplications(t *testing.T) {
	s, db, keys, ordersRepo := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin")
	ctx := deliveryTestContext()
	billingRepo, err := s.repositories.Create(ctx, "admin", repository.Input{
		Name: "billing", Provider: model.GitProviderGeneric, CloneURL: "https://git.example.com/team/billing.git",
		DefaultBranch: "main", AuthType: model.GitAuthNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	orders := templateNameTestApp(t, s, ordersRepo, "orders_app")
	billing := templateNameTestApp(t, s, billingRepo.ID, "billing_app")
	input := templateNameTestInput("代码校验", 0)
	input.Source.Config = model.WorkflowNodeConfig{Branch: "main", Events: []string{"push"}}
	created, err := s.CreateWorkflowTemplate(ctx, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	ref := WorkflowReference{ID: created.WorkflowTemplate.ID, Revision: created.WorkflowTemplate.Revision}
	if id, err := s.LinkWorkflowApplications(ctx, "admin", ref, []string{orders.ID, billing.ID}); err != nil || id != ref.ID {
		t.Fatalf("关联流水线失败: id=%s err=%v", id, err)
	}
	assertLinkedCount := func(want int) {
		t.Helper()
		rows, err := s.ListWorkflowCatalog(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == ref.ID && row.ApplicationCount == want {
				return
			}
		}
		t.Fatalf("目录中没有关联 %d 个应用的流水线 %s", want, ref.ID)
	}
	assertLinkedCount(2)
	binding := func(app *model.Application, revision uint64) string {
		t.Helper()
		found, err := s.FindApplication(ctx, app.ID)
		if err != nil || len(found.Workflows) != 1 {
			t.Fatalf("读取%s的关联失败: %v", app.Name, err)
		}
		flow := found.Workflows[0]
		if flow.WorkflowTemplateID != ref.ID || flow.WorkflowTemplateRevision != revision || flow.Name != input.Name {
			t.Fatalf("%s关联定义不符: %s v%d %s", app.Name, flow.WorkflowTemplateID, flow.WorkflowTemplateRevision, flow.Name)
		}
		return flow.ID
	}
	ordersID, billingID := binding(orders, ref.Revision), binding(billing, ref.Revision)
	if ordersID == billingID {
		t.Fatal("不同应用复用了同一关联标识")
	}

	s.repositories = repository.NewService(db, keys, credential.NewService(db, keys),
		repository.NewGitClient(config.Git{Timeout: 10 * time.Second}), repository.WithCheckoutDirectory(t.TempDir()))
	commitOrders := localWorkflowSource(t, s, ordersRepo)
	commitBilling := localWorkflowSource(t, s, billingRepo.ID)
	commitOrders("订单初版")
	commitBilling("账单初版")
	unchanged := func(app *model.Application) {
		t.Helper()
		if _, run, err := s.SyncApplication(t.Context(), app.ID, "poll"); err != nil || run != nil {
			t.Fatalf("%s没有新提交却触发或轮询失败: %v", app.Name, err)
		}
	}
	trigger := func(app *model.Application, workflowID, sha string) string {
		t.Helper()
		_, run, err := s.SyncApplication(t.Context(), app.ID, "poll")
		if err != nil || run == nil {
			t.Fatalf("%s未触发: %v", app.Name, err)
		}
		if run.ApplicationID != app.ID || run.WorkflowID != workflowID || run.Trigger != "poll_push" || run.Ref != "refs/heads/main" || run.CommitSHA != sha || run.CurrentNodeID != "manual" {
			t.Fatalf("触发来源或执行节点不符: app=%s flow=%s ref=%s sha=%s node=%s", run.ApplicationID, run.WorkflowID, run.Ref, run.CommitSHA, run.CurrentNodeID)
		}
		var source model.PipelineRunRepository
		if err := db.First(&source, "pipeline_run_id = ?", run.ID).Error; err != nil || source.RepositoryID != app.RepositoryID || source.CommitSHA != sha {
			t.Fatalf("%s运行固定的代码源不符: repo=%s sha=%s err=%v", app.Name, source.RepositoryID, source.CommitSHA, err)
		}
		return run.ID
	}
	unchanged(orders)
	unchanged(billing)
	orderRun := trigger(orders, ordersID, commitOrders("调整库存"))
	unchanged(billing)
	billingRun := trigger(billing, billingID, commitBilling("更新账单"))
	unchanged(orders)

	input.Revision = ref.Revision
	input.Name = "新版校验"
	input.Stages[0].Tasks[0].Name = "新版放行"
	if _, err := s.SaveWorkflowTemplate(ctx, ref.ID, "admin", input); err != nil {
		t.Fatal(err)
	}
	if binding(orders, ref.Revision+1) != ordersID || binding(billing, ref.Revision+1) != billingID {
		t.Fatal("更新定义后应用关联标识发生变化")
	}
	assertRun := func(id, appID, task string, status model.PipelineRunStatus) {
		t.Helper()
		run, err := s.FindRun(ctx, id)
		if err != nil || run.ApplicationID != appID || run.Status != status || run.ExecutionGraph == nil ||
			len(run.ExecutionGraph.Stages) != 1 || len(run.ExecutionGraph.Stages[0].Tasks) != 1 || run.ExecutionGraph.Stages[0].Tasks[0].Name != task {
			t.Fatalf("运行 %s 状态或快照不符: %v", id, err)
		}
	}
	if _, err := s.AdvanceRun(ctx, orderRun, "admin", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteApplicationWorkflow(ctx, orders.ID, ordersID); err != nil {
		t.Fatal(err)
	}
	assertLinkedCount(1)
	assertRun(orderRun, orders.ID, "人工放行", model.PipelineRunSucceeded)
	assertRun(billingRun, billing.ID, "人工放行", model.PipelineRunRunning)
	if app, err := s.FindApplication(ctx, orders.ID); err != nil || len(app.Workflows) != 0 || binding(billing, ref.Revision+1) != billingID {
		t.Fatalf("解除单个关联后应用流水线不符: %v", err)
	}
	if _, err := s.AdvanceRun(ctx, billingRun, "admin", ""); err != nil {
		t.Fatal(err)
	}
	newRun := trigger(billing, billingID, commitBilling("增加账单明细"))
	assertRun(newRun, billing.ID, "新版放行", model.PipelineRunRunning)
	if runs, err := s.ListRuns(ctx, 10); err != nil || len(runs) != 3 || runs[0].ID != newRun || runs[1].ID != billingRun || runs[2].ID != orderRun {
		t.Fatalf("两应用的三次提交未得到三条独立历史记录: count=%d err=%v", len(runs), err)
	}
}

// 仅在隔离测试库指向临时 Git 仓库，分支轮询和运行创建都走正式服务。
func localWorkflowSource(t *testing.T, s *Service, repoID string) func(string) string {
	t.Helper()
	dir := t.TempDir()
	remote, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := remote.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Model(&model.GitRepository{}).Where("uuid = ?", repoID).Update("clone_url", dir).Error; err != nil {
		t.Fatal(err)
	}
	return func(message string) string {
		t.Helper()
		hash, err := tree.Commit(message, &git.CommitOptions{
			AllowEmptyCommits: true, Author: &object.Signature{Name: "测试", Email: "test@example.invalid", When: time.Now()},
		})
		if err != nil {
			t.Fatal(err)
		}
		return hash.String()
	}
}
