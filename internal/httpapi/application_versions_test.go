package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"edo/internal/model"
	"edo/internal/pipeline"
	"edo/internal/repository"
)

func TestApplicationVersionsHTTPSharedScopeAndPermission(t *testing.T) {
	f := newSharedArtifactFixture(t)
	path := "/applications/" + f.application + "/versions"
	postPath := path + "/release/promotion"
	read := func(want int) string {
		t.Helper()
		res := deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.cookie, http.MethodGet, path, f.project.ID, nil)
		assertSharedArtifactStatus(t, res, want)
		return res.Body.String()
	}
	previewAndExecute := func(want int) {
		t.Helper()
		for _, suffix := range []string{"/preview", ""} {
			res := deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.cookie, http.MethodPost, postPath+suffix, f.project.ID, map[string]any{"workflow_id": "invalid"})
			assertSharedArtifactStatus(t, res, want)
		}
	}
	grant := func(permissions ...string) {
		t.Helper()
		role := createRoleForHTTPTest(t, f.router, f.adminCookie, "version-"+uuid.NewString()[:8], permissions)
		f.setRoles(t, role)
	}
	grant("application.read", "artifact.read")
	read(http.StatusForbidden)
	previewAndExecute(http.StatusForbidden)
	permissions := []string{"application.read", "artifact.read", "deployment.read", "pipeline_run.read", "workflow.read"}
	grant(permissions...)
	previewAndExecute(http.StatusForbidden)
	for _, project := range []string{f.ownerProject, f.project.ID} {
		run := model.PipelineRun{ID: uuid.NewString(), ProjectID: project, DepartmentID: f.admin.DepartmentID, ApplicationID: f.application, Status: model.PipelineRunSucceeded, CreatedBy: f.admin.ID}
		if err := f.db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		release := model.DeploymentRecord{ID: uuid.NewString(), ProjectID: project, DepartmentID: f.admin.DepartmentID, ApplicationID: f.application, PipelineRunID: run.ID, TargetName: project, TargetID: uuid.NewString(), Operation: model.DeploymentRelease, Status: model.DeploymentSucceeded, ComposeYAML: "secret-compose-snapshot", CommandScript: "private-deploy-script"}
		if err := f.db.Create(&release).Error; err != nil {
			t.Fatal(err)
		}
	}
	read(http.StatusNotFound)
	owner := deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.adminCookie, http.MethodGet, path, f.ownerProject, nil)
	assertSharedArtifactStatus(t, owner, http.StatusOK)
	raw := owner.Body.String()
	var response struct {
		Versions []pipeline.ApplicationVersion `json:"versions"`
	}
	if err := json.Unmarshal([]byte(raw), &response); err != nil || len(response.Versions) != 1 || response.Versions[0].TargetName != f.ownerProject || strings.Contains(raw, "secret-compose") || strings.Contains(raw, "private-deploy") {
		t.Fatalf("来源项目版本读取越界或泄漏执行快照 %s %v", raw, err)
	}
	grant(append(permissions, "pipeline_run.execute")...)
	previewAndExecute(http.StatusNotFound)
	for _, suffix := range []string{"/preview", ""} {
		invalid := deliveryVariableProjectRequest(t, f.streamBoundaryFixture, f.adminCookie, http.MethodPost, postPath+suffix, f.ownerProject, map[string]any{"workflow_id": "invalid"})
		assertSharedArtifactStatus(t, invalid, http.StatusConflict)
	}
	f.setAssignment(t, []string{})
	read(http.StatusNotFound)
	previewAndExecute(http.StatusNotFound)
}

func TestApplicationVersionsHTTPPromotionConfirmationAndRevocation(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	f := newReleasePlanExecutionHTTPFixture(t, commit)
	defer f.close()
	repo, err := f.repositories.Create(context.Background(), "admin", repository.Input{Name: "晋级测试", Provider: model.GitProviderGeneric, CloneURL: "https://git.example.com/team/versions.git", DefaultBranch: "main", AuthType: model.GitAuthNone})
	if err != nil {
		t.Fatal(err)
	}
	app, workflowID, _, _ := createReleasePlanExecutionHTTPApplication(t, f.pipelines, f.db, repo.ID)
	var workflow model.ReleaseWorkflow
	if err := f.db.First(&workflow, "uuid = ?", workflowID).Error; err != nil {
		t.Fatal(err)
	}
	workflow.Stages[0].Tasks = workflow.Stages[0].Tasks[:1]
	if err := f.db.Save(&workflow).Error; err != nil {
		t.Fatal(err)
	}
	stored := createReleasePlanExecutionHTTPArtifact(t, f.db, app, commit)
	var registry model.ImageRegistry
	if err := f.db.First(&registry).Error; err != nil {
		t.Fatal(err)
	}
	stored.StorageKind, stored.ImageRegistryID = model.ArtifactStorageKindRegistry, registry.ID
	stored.ImageRef = "registry.example.com/team/app@" + stored.Digest
	stored.LocalImageID, stored.RuntimeID = "", ""
	if err := f.db.Save(stored).Error; err != nil {
		t.Fatal(err)
	}
	run := model.PipelineRun{ID: stored.PipelineRunID, ApplicationID: app.ID, Status: model.PipelineRunSucceeded, CreatedBy: "admin"}
	if err := f.db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	version := model.DeploymentRecord{ID: uuid.NewString(), ApplicationID: app.ID, PipelineRunID: run.ID, ArtifactID: stored.ID, Image: stored.ImageRef, TargetID: uuid.NewString(), Operation: model.DeploymentRelease, Status: model.DeploymentSucceeded}
	if err := f.db.Create(&version).Error; err != nil {
		t.Fatal(err)
	}
	admin := loginForDepartmentTest(t, f.router, "admin")
	path := "/api/v1/applications/" + app.ID + "/versions/" + version.ID + "/promotion"
	post := func(suffix, confirmation string, want int) []byte {
		t.Helper()
		res := performJSONRequest(t, f.router, http.MethodPost, path+suffix, map[string]string{"workflow_id": workflowID, "confirmation": confirmation}, admin)
		if res.Code != want {
			t.Fatalf("晋级状态码 %d，预期 %d，响应 %s", res.Code, want, res.Body.String())
		}
		return res.Body.Bytes()
	}
	var checked struct {
		Preview pipeline.PromotionPreview `json:"preview"`
	}
	if err := json.Unmarshal(post("/preview", "", http.StatusOK), &checked); err != nil || checked.Preview.Digest != stored.Digest || len(checked.Preview.Gates) != 2 {
		t.Fatalf("预检未绑定制品及审批 %+v %v", checked, err)
	}
	confirmation := checked.Preview.Confirmation
	post("", "", http.StatusConflict)
	post("", confirmation+"1", http.StatusConflict)
	if err := f.db.Model(&stored).Update("digest", "sha256:"+strings.Repeat("1", 64)).Error; err != nil {
		t.Fatal(err)
	}
	post("", confirmation, http.StatusConflict)
	if err := f.db.Model(&stored).Update("digest", checked.Preview.Digest).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&stored).Update("status", model.ArtifactStatusExpired).Error; err != nil {
		t.Fatal(err)
	}
	post("", confirmation, http.StatusConflict)
	var count int64
	if err := f.db.Model(&model.PipelineRun{}).Where("application_id = ?", app.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("预览或过期确认创建了运行 %d %v", count, err)
	}

	if err := f.db.Model(&stored).Update("status", model.ArtifactStatusAvailable).Error; err != nil {
		t.Fatal(err)
	}
	var completed struct {
		Run model.PipelineRun `json:"pipeline_run"`
	}
	if err := json.Unmarshal(post("", confirmation, http.StatusOK), &completed); err != nil || completed.Run.Status != model.PipelineRunAwaitingApproval || completed.Run.ArtifactID != stored.ID || completed.Run.ExecutionJobID != "" {
		t.Fatalf("晋级未保留审核 %+v %v", completed, err)
	}
	post("", confirmation, http.StatusOK)
	if err := f.db.Model(&model.PipelineRun{}).Where("application_id = ?", app.ID).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("重复提交未复用运行 %d %v", count, err)
	}
}
