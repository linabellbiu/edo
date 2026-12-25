package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"edo/internal/deployment"
	"edo/internal/model"
	"edo/internal/pipeline"
)

func TestRollbackCommitVisibility(t *testing.T) {
	f, admin, project := projectResourceHTTPFixture(t)
	repo := createRepositoryForDepartmentTest(t, f.router, admin, "rollback-commit-repo")
	app := createApplicationForDepartmentTest(t, f.router, admin, "rollback_commit", repo)
	run := model.PipelineRun{ID: uuid.NewString(), WorkflowID: uuid.NewString(), ApplicationID: app,
		ProjectID: project, DepartmentID: f.admin.DepartmentID, CommitMessage: "修复镜像标签", Status: model.PipelineRunSucceeded}
	record := model.DeploymentRecord{ID: uuid.NewString(), PipelineRunID: run.ID, ProjectID: project,
		DepartmentID: run.DepartmentID, ApplicationID: app, Platform: model.DeploymentDocker,
		TargetID: uuid.NewString(), Image: "sample:1", ImageDisplay: "sample:v1", Status: model.DeploymentSucceeded}
	for _, row := range []any{&run, &record} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	viewer := createRoleForHTTPTest(t, f.router, admin, "rollback-reader", []string{"deployment.read"})
	if err := grantProjectRole(t.Context(), f.deps.Access, f.admin, project, f.user.ID, viewer); err != nil {
		t.Fatal(err)
	}
	preview := func() deployment.RollbackPreview {
		t.Helper()
		resp := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, "/deployments/"+record.ID+"/rollback-preview", project, nil)
		var result struct {
			Preview deployment.RollbackPreview `json:"rollback"`
		}
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &result) != nil || result.Preview.CurrentVersion.ImageDisplay != record.ImageDisplay {
			t.Fatalf("首版仍应可预检并展示版本名: %d %s", resp.Code, resp.Body.String())
		}
		return result.Preview
	}
	if preview().CurrentVersion.CommitMessage != "" {
		t.Fatal("只有部署查看权不能读取 Git 提交说明")
	}
	const latest = "/pipeline-runs/latest-by-workflow?view=commits"
	if resp := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, latest, project, nil); resp.Code != http.StatusForbidden {
		t.Fatalf("流水线提交说明未独立鉴权: %d", resp.Code)
	}
	reader := createRoleForHTTPTest(t, f.router, admin, "rollback-run-reader", []string{"pipeline_run.read"})
	if err := grantProjectRole(t.Context(), f.deps.Access, f.admin, project, f.user.ID, reader); err != nil {
		t.Fatal(err)
	}
	if got := preview(); got.CanRollback || got.CurrentVersion.CommitMessage != run.CommitMessage {
		t.Fatalf("没有上一版本时也应展示提交说明: %+v", got)
	}
	resp := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, latest, project, nil)
	var result struct {
		Runs []pipeline.WorkflowCommit `json:"pipeline_runs"`
	}
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &result) != nil || len(result.Runs) != 1 ||
		result.Runs[0].RowID != run.RowID || result.Runs[0].WorkflowID != run.WorkflowID || result.Runs[0].CommitMessage != run.CommitMessage ||
		strings.Contains(resp.Body.String(), "execution_graph") {
		t.Fatalf("流水线目录提交说明不正确: %d %s", resp.Code, resp.Body.String())
	}
	if err := f.db.Create(&model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: project,
		ResourceKind: "application", ResourceID: app, IsRemoved: true, CreatedBy: f.admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if preview().CurrentVersion.CommitMessage != "" {
		t.Fatal("移除项目应用后仍展示提交说明")
	}
	resp = deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, latest, project, nil)
	if resp.Code != http.StatusOK || strings.Contains(resp.Body.String(), run.CommitMessage) {
		t.Fatalf("目录仍能读取移除应用的提交说明: %d %s", resp.Code, resp.Body.String())
	}
}
