package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

func TestDeploymentLocationLabelHTTP(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, value *gorm.DB) { db = value })
	t.Cleanup(cleanup)

	app := model.Application{ID: "label-app", Name: "label_app", RepositoryID: "label-repo", IsActive: true}
	target := &model.DeploymentTarget{Platform: model.DeploymentDocker, HostIDs: []string{"httpapi-deployment-host"}}
	task := model.WorkflowNode{ID: "publish", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{
		InlineDeploymentPlan: &model.WorkflowDeploymentPlan{Kind: model.DeploymentPlanDocker, DeploymentTarget: target},
	}}
	flow := model.ReleaseWorkflow{ID: "label-flow", ApplicationID: app.ID, Name: "应用发布", Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{task}}}}
	run := model.PipelineRun{ID: "label-run", ApplicationID: app.ID, WorkflowID: flow.ID}
	node := model.DeploymentHostNodeID(task.ID, target.HostIDs[0])
	planID, targetID := model.InlineDeploymentIdentity(flow.ID, node)
	record := model.DeploymentRecord{
		ID: "label-deploy", ApplicationID: app.ID, PipelineRunID: run.ID, WorkflowNodeID: node,
		DeploymentPlanID: planID, DeploymentPlanKind: model.DeploymentPlanDocker, TargetID: targetID,
		Platform: target.Platform, HostID: target.HostIDs[0], RuntimeID: "label-docker", WorkloadName: "demo", Status: model.DeploymentSucceeded,
	}
	for _, row := range []any{&model.GitRepository{ID: app.RepositoryID, Name: "label-repo"}, &app, &flow, &run, &record} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	admin := loginForDepartmentTest(t, router, "admin")
	member := func(name string, permissions ...string) *http.Cookie {
		t.Helper()
		role := createRoleForHTTPTest(t, router, admin, name, permissions)
		createUserForHTTPTest(t, router, admin, name, "", []string{role})
		return loginForDepartmentTest(t, router, name)
	}
	path := "/api/v1/deployments/" + record.ID + "/location-label"
	put := func(actor *http.Cookie, body map[string]string, status int) {
		t.Helper()
		res := performJSONRequest(t, router, http.MethodPut, path, body, actor)
		if res.Code != status {
			t.Fatalf("修改部署位置标注期望 %d，实际 %d %s", status, res.Code, res.Body.String())
		}
		if status == http.StatusOK {
			var result struct {
				Label *string `json:"location_label"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil || result.Label == nil || *result.Label != strings.TrimSpace(body["location_label"]) {
				t.Fatalf("修改后未返回保存的标注：%s", res.Body.String())
			}
		}
	}
	body := map[string]string{"location_label": " A测试 ", "previous_label": ""}
	put(member("no-app-read", "application.update", "deployment.read"), body, http.StatusForbidden)
	put(member("no-app-update", "application.read", "deployment.read", "deployment.execute"), body, http.StatusForbidden)
	put(member("no-deploy-read", "application.read", "application.update"), body, http.StatusForbidden)
	editor := member("label-editor", "application.read", "application.update", "deployment.read")
	put(editor, map[string]string{"location_label": "A测试"}, http.StatusBadRequest)
	put(editor, map[string]string{"previous_label": ""}, http.StatusBadRequest)
	put(editor, map[string]string{"location_label": "A\n测试", "previous_label": ""}, http.StatusBadRequest)
	put(editor, body, http.StatusOK)
	put(editor, map[string]string{"location_label": "B测试", "previous_label": ""}, http.StatusConflict)
	other := createOrdinaryProjectForHTTPTest(t, router, admin, "另一个项目", database.DefaultDepartmentID)
	testProjectScopes.Store(admin.Value, other)
	put(admin, map[string]string{"location_label": "误改", "previous_label": "A测试"}, http.StatusNotFound)

	read := func(label string) {
		t.Helper()
		response := performJSONRequest(t, router, http.MethodGet, "/api/v1/deployments/locations", nil, editor)
		var result struct {
			Deployments []struct {
				ID    string  `json:"id"`
				Label *string `json:"location_label"`
			} `json:"deployments"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Deployments) != 1 ||
			result.Deployments[0].ID != record.ID || result.Deployments[0].Label == nil || *result.Deployments[0].Label != label {
			t.Fatalf("回读位置标注失败：%d %s", response.Code, response.Body.String())
		}
	}
	read("A测试")
	put(editor, map[string]string{"location_label": "B测试", "previous_label": "A测试"}, http.StatusOK)
	read("B测试")
	put(editor, map[string]string{"location_label": "", "previous_label": "B测试"}, http.StatusOK)
	read("")
	var count int64
	if err := db.Model(&model.AuditLog{}).Where("action = ? AND resource_id = ? AND result = ?", "deployment.location_label.update", record.ID, model.AuditSucceeded).Count(&count).Error; err != nil || count != 3 {
		t.Fatalf("每次命名、修改和清除都应记录成功审计：%d %v", count, err)
	}
}
