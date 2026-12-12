package pipeline

import (
	"errors"
	"strings"
	"testing"

	"edo/internal/database"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/repository"
	"edo/internal/testutil"
)

func TestIngressPreviewBindsLivePRDeploymentAndRepository(t *testing.T) {
	db := testutil.NewDatabase(t)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: "project", DepartmentID: database.DefaultDepartmentID})
	sha := strings.Repeat("b", 40)
	pr := repository.PullRequestRef{Number: 16, Ref: "refs/pull/16/head", SHA: sha, SourceBranch: "feature", TargetBranch: "main", State: "open"}
	lister := &pipelineRefLister{refs: repository.RefResult{PullRequests: []repository.PullRequestRef{pr}}}
	s := NewService(db, repository.NewService(db, nil, nil, lister), nil)
	for _, item := range []any{
		&model.GitRepository{ID: "repo", Name: "source", IsActive: true},
		&model.Application{ID: "app", Name: "app", RepositoryID: "repo", IsActive: true},
		&model.PipelineRun{ID: "run", ApplicationID: "app", Trigger: "poll_pr", TriggerAction: "opened", Status: model.PipelineRunSucceeded, SourceBranch: pr.SourceBranch, TargetBranch: pr.TargetBranch, Ref: pr.Ref, CommitSHA: sha},
		&model.PipelineRunRepository{ID: "frozen", PipelineRunID: "run", RepositoryID: "repo", Ref: pr.Ref, CommitSHA: sha, Status: model.PipelineRunRepositoryReady},
		&model.DeploymentRecord{ID: "dep", ApplicationID: "app", PipelineRunID: "run", Platform: model.DeploymentKubernetes, Operation: model.DeploymentRelease, Status: model.DeploymentSucceeded, RuntimeID: "cluster", Namespace: "dev", WorkloadName: "site", KubernetesUID: "uid", Image: "site:v1"},
	} {
		if err := db.WithContext(ctx).Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	target := &kube.IngressProxyInput{Cluster: "cluster", Namespace: "dev", Service: "site"}
	check := func() (*PreviewCheck, error) { return s.CheckIngressPreview(ctx, "dep", target, "uid", "site:v1") }
	got, err := check()
	if err != nil || got.Source.Number != 16 || got.Source.Commit != sha || got.State != "open" {
		t.Fatalf("未匹配 PR: %+v %v", got, err)
	}
	target.Namespace = "other"
	if _, err := check(); !errors.Is(err, kube.ErrProxyPreview) {
		t.Fatal("跨命名空间预览")
	}
	target.Namespace = "dev"
	lister.refs.PullRequests[0].SHA = "changed"
	if _, err := check(); !errors.Is(err, kube.ErrProxyPreview) {
		t.Fatal("过期提交预览")
	}
	lister.refs.PullRequests[0].State = "merged"
	if _, err := check(); !errors.Is(err, kube.ErrProxyPreview) {
		t.Fatal("已合并 PR 不能创建预览")
	}
	got, err = s.CheckIngressPreview(ctx, "dep", nil, "", "")
	if err != nil || got.State != "merged" {
		t.Fatalf("已合并状态失真: %+v %v", got, err)
	}
	lister.pullRequestErr = repository.ErrPullRequestMetadata
	if _, err := s.CheckIngressPreview(ctx, "dep", nil, "", ""); !errors.Is(err, kube.ErrProxyPreview) {
		t.Fatal("无法读取 PR 不能推断其已关闭")
	}
}
