package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

func TestApplicationDeploymentLocationsHTTP(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, value *gorm.DB) { db = value })
	t.Cleanup(cleanup)

	app := model.Application{ID: uuid.NewString(), Name: "locations_app", RepositoryID: "locations-repo", IsActive: true}
	run := model.PipelineRun{ID: "locations-run", ApplicationID: app.ID, WorkflowID: "locations-flow",
		Ref: "refs/heads/release/v1", Trigger: "poll_push", TargetBranch: "release/v1", CommitMessage: "订单校验",
		WorkflowSnapshot: `{"workflow_name":"生产发布","stages":[{"tasks":[{"id":"deploy","config":{"compose":{"resolved_project_name":"demo","project_name":"obsolete"}}}]}]}`}
	workflow := model.ReleaseWorkflow{ID: run.WorkflowID, ApplicationID: app.ID, Name: "更名后的流水线"}
	planID, targetID := model.InlineDeploymentIdentity(run.WorkflowID, "deploy")
	record := model.DeploymentRecord{
		ID: "locations-deploy", ApplicationID: app.ID, PipelineRunID: run.ID, WorkflowNodeID: "deploy",
		DeploymentPlanID: planID, DeploymentPlanKind: model.DeploymentPlanComposeStack, TargetID: targetID,
		Platform: model.DeploymentSSH, HostID: "httpapi-deployment-host", WorkingDirectory: "/private/work", Status: model.DeploymentSucceeded,
	}
	for _, row := range []any{&model.GitRepository{ID: app.RepositoryID, Name: "locations-repo"}, &app, &workflow, &run, &record} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	admin := loginForDepartmentTest(t, router, "admin")
	path := "/api/v1/deployments/" + record.ID + "/location-label"
	body := map[string]string{"location_label": "A测试", "previous_label": ""}
	removed := performJSONRequest(t, router, http.MethodPut, path, body, admin)
	var missing errorResponse
	if removed.Code != http.StatusNotFound || json.Unmarshal(removed.Body.Bytes(), &missing) != nil || missing.Code != "not_found" {
		t.Fatalf("位置命名接口应已移除，实际状态码 %d，错误码 %s", removed.Code, missing.Code)
	}

	member := func(name string, permissions ...string) *http.Cookie {
		t.Helper()
		role := createRoleForHTTPTest(t, router, admin, name, permissions)
		createUserForHTTPTest(t, router, admin, name, "", []string{role})
		return loginForDepartmentTest(t, router, name)
	}
	const locations = "/api/v1/deployments/locations"
	for _, actor := range []*http.Cookie{member("no-app-read", "deployment.read"), member("no-deploy-read", "application.read")} {
		if res := performJSONRequest(t, router, http.MethodGet, locations, nil, actor); res.Code != http.StatusForbidden {
			t.Fatalf("缺少应用或部署读取权限时应拒绝，实际状态码 %d", res.Code)
		}
	}
	read := func(actor *http.Cookie, ids ...string) []map[string]any {
		t.Helper()
		target := locations
		if len(ids) > 0 {
			target += "?ids=" + ids[0]
		}
		res := performJSONRequest(t, router, http.MethodGet, target, nil, actor)
		var result struct {
			Deployments []map[string]any `json:"deployments"`
		}
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil {
			t.Fatalf("读取实例失败，实际状态码 %d", res.Code)
		}
		return result.Deployments
	}
	rows := read(member("instance-reader", "application.read", "deployment.read"))
	if len(rows) != 1 || rows[0]["id"] != record.ID || rows[0]["host_id"] != record.HostID || rows[0]["compose_project"] != "demo" {
		t.Fatal("实例应保留真实主机和运行时解析的 Compose 项目")
	}
	for _, key := range []string{"location_label", "location_directory", "working_directory", "ref", "source_branch", "target_branch", "trigger", "commit_message", "workflow_snapshot"} {
		if _, exists := rows[0][key]; exists {
			t.Fatalf("实例不应返回 %s", key)
		}
	}
	if scoped := read(admin, app.ID); len(scoped) != 1 || scoped[0]["id"] != record.ID {
		t.Fatal("当前应用应保留对应实例")
	}
	if len(read(admin, uuid.NewString())) != 0 {
		t.Fatal("其他应用的更新不能重读本应用实例")
	}
	rows = read(admin)
	if len(rows) != 1 || rows[0]["ref"] != run.Ref || rows[0]["trigger"] != run.Trigger || rows[0]["target_branch"] != run.TargetBranch || rows[0]["workflow_name"] != "生产发布" || rows[0]["commit_message"] != run.CommitMessage {
		t.Fatal("实例应保留部署时的流水线名称、实际触发分支和提交说明")
	}
	other := createOrdinaryProjectForHTTPTest(t, router, admin, "另一个项目", database.DefaultDepartmentID)
	testProjectScopes.Store(admin.Value, other)
	if len(read(admin)) != 0 || len(read(admin, app.ID)) != 0 {
		t.Fatal("不得读取其他项目的实例")
	}
}
