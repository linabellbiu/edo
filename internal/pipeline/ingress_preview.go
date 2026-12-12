package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/repository"
)

// PreviewCheck 只返回平台已核实的 PR 身份和提交，不返回仓库凭据或流水线快照。
type PreviewCheck struct {
	State  string             `json:"state"`
	Source kube.PreviewSource `json:"source"`
}

func previewState(run model.PipelineRun, refs repository.RefResult) (int64, string, error) {
	if refs.PullRequestError != nil {
		return 0, "", refs.PullRequestError
	}
	for _, pr := range refs.PullRequests {
		if pr.Ref != run.Ref || pr.Number < 1 {
			continue
		}
		switch {
		case pr.State == "merged":
			return pr.Number, "merged", nil
		case pr.State != "open":
			return pr.Number, "closed", nil
		case pr.SHA != run.CommitSHA || pr.SourceBranch != run.SourceBranch || pr.TargetBranch != run.TargetBranch:
			return pr.Number, "changed", nil
		default:
			return pr.Number, "open", nil
		}
	}
	// 平台最近已合并列表有上限，未列出只意味着不在开放列表，不能声称已合并。
	return 0, "missing", nil
}

// CheckIngressPreview 始终使用当前项目固定的原始发布，不接受客户端声称的 PR 或提交。
func (s *Service) CheckIngressPreview(ctx context.Context, deploymentID string, target *kube.IngressProxyInput, workloadUID, image string) (*PreviewCheck, error) {
	fail := func(err error) (*PreviewCheck, error) {
		slog.WarnContext(ctx, "核验 PR 预览发布来源失败", "operation", "ingress_preview_source", "deployment_id", deploymentID, "err", err)
		return nil, kube.ErrProxyPreview
	}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || deploymentID == "" || len(deploymentID) > 36 || s.repositories == nil {
		return fail(kube.ErrProxyPreview)
	}
	db := s.db.WithContext(ctx)
	var record model.DeploymentRecord
	if err := db.Select("uuid, project_id, department_id, application_id, pipeline_run_id, target_id, kubernetes_uid, runtime_id, namespace, workload_name, image, runtime_deleted_at").
		Where("uuid = ? AND platform = ? AND operation = ? AND status = ?", deploymentID, model.DeploymentKubernetes, model.DeploymentRelease, model.DeploymentSucceeded).Take(&record).Error; err != nil {
		return fail(err)
	}
	if target != nil && (record.RuntimeDeletedAt != nil || record.RuntimeID != target.Cluster || record.Namespace != target.Namespace ||
		record.WorkloadName != target.Service || record.KubernetesUID == "" || record.KubernetesUID != workloadUID || record.Image != image) {
		return fail(kube.ErrProxyPreview)
	}
	var run model.PipelineRun
	if err := db.Select("uuid, application_id, status, ref, trigger_action, commit_sha, source_branch, target_branch").
		Where("uuid = ? AND department_id = ? AND application_id = ? AND pipeline_runs.trigger = ? AND status = ?", record.PipelineRunID, record.DepartmentID, record.ApplicationID, polledRunTrigger("pr"), model.PipelineRunSucceeded).
		Take(&run).Error; err != nil {
		return fail(err)
	}
	action := normalizePullRequestAction(run.TriggerAction)
	if action != "opened" && action != "updated" || run.SourceBranch == "" || run.TargetBranch == "" || strings.TrimSpace(run.CommitSHA) == "" {
		return fail(kube.ErrProxyPreview)
	}
	var app model.Application
	if err := db.Select("uuid, repository_id, project_id, created_by").Where("uuid = ? AND department_id = ? AND is_active = ?", record.ApplicationID, record.DepartmentID, true).Take(&app).Error; err != nil {
		return fail(err)
	}
	var frozen model.PipelineRunRepository
	if err := db.Select("repository_id, ref, commit_sha").Where("pipeline_run_id = ? AND repository_id = ?", run.ID, app.RepositoryID).Take(&frozen).Error; err != nil {
		return fail(err)
	}
	if frozen.Ref != run.Ref || frozen.CommitSHA != run.CommitSHA {
		return fail(kube.ErrProxyPreview)
	}
	refs, err := s.repositories.PollState(credential.WithApplication(ctx, &app), frozen.RepositoryID, true)
	if err != nil {
		return fail(err)
	}
	number, state, err := previewState(run, refs)
	if err != nil {
		return fail(err)
	}
	if target != nil && state != "open" {
		return fail(errors.New("PR 已更新或不在开放列表"))
	}
	return &PreviewCheck{State: state, Source: kube.PreviewSource{TargetID: record.TargetID, DeploymentID: record.ID, ApplicationID: app.ID, RepositoryID: frozen.RepositoryID, Number: number, Commit: run.CommitSHA}}, nil
}
