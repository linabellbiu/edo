package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
)

func TestWorkflowAssociationHTTP(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, value *gorm.DB) { db = value })
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	repo := createRepositoryForDepartmentTest(t, router, admin, "关联测试仓库")
	app := func(name string) string {
		return createApplicationForDepartmentTest(t, router, admin, name, repo)
	}
	a, b, c, d := app("first"), app("second"), app("third"), app("fourth")
	source := model.ReleaseWorkflow{
		ID: "source-flow", ProjectID: database.DefaultProjectID(database.DefaultDepartmentID), DepartmentID: database.DefaultDepartmentID,
		ApplicationID: a, Name: "多应用发布", SchemaVersion: 1, Revision: 3, IsActive: true,
		Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger, Name: "代码源", Config: model.WorkflowNodeConfig{Events: []string{"manual"}}},
		Stages: []model.WorkflowStage{{ID: "check", Name: "审核", Tasks: []model.WorkflowNode{{ID: "manual", Type: model.WorkflowNodeManual, Name: "人工放行"}}}},
	}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	link := func(cookie *http.Cookie, id, from string, revision int, targets []string, status int) string {
		t.Helper()
		r := performJSONRequest(t, router, http.MethodPost, "/api/v1/workflows/"+id+"/applications", map[string]any{
			"source_application_id": from, "revision": revision, "application_ids": targets,
		}, cookie)
		if r.Code != status {
			t.Fatalf("关联应用 HTTP %d, 期望 %d: %.400s", r.Code, status, r.Body.String())
		}
		if status != http.StatusOK {
			return ""
		}
		var result struct{ ID string }
		if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil || result.ID == "" {
			t.Fatal("缺少流水线标识")
		}
		return result.ID
	}
	role := createRoleForHTTPTest(t, router, admin, "link-reader", []string{"workflow.read", "application.read", "workflow.create"})
	createUserForHTTPTest(t, router, admin, "link-reader", database.DefaultDepartmentID, []string{role})
	reader := loginForDepartmentTest(t, router, "link-reader")
	link(reader, source.ID, a, 3, []string{b}, http.StatusForbidden)
	link(admin, source.ID, a, 1, []string{b}, http.StatusConflict)
	foreign := model.Application{ID: "other-project-application", ProjectID: "other-project", Name: "other-app", RepositoryID: repo, DepartmentID: database.DefaultDepartmentID}
	if err := db.Create(&foreign).Error; err != nil {
		t.Fatal(err)
	}
	link(admin, source.ID, a, 3, []string{b, foreign.ID}, http.StatusNotFound)
	if err := db.First(&source, "uuid = ?", source.ID).Error; err != nil || source.WorkflowTemplateID != "" || source.Revision != 3 {
		t.Fatal("拒绝关联时改动了原始流水线", err)
	}
	definition := link(admin, source.ID, a, 3, []string{b, c, b}, http.StatusOK)
	link(admin, source.ID, a, 3, []string{d}, http.StatusConflict)
	link(admin, definition, "", 1, []string{b, d}, http.StatusConflict)
	load := func(want int) map[string]model.ReleaseWorkflow {
		t.Helper()
		var rows []model.ReleaseWorkflow
		if err := db.Where("workflow_template_id = ?", definition).Find(&rows).Error; err != nil || len(rows) != want {
			t.Fatalf("预期 %d 个关联，实际 %d 个，错误 %v", want, len(rows), err)
		}
		result := map[string]model.ReleaseWorkflow{}
		for _, w := range rows {
			result[w.ApplicationID] = w
		}
		if len(result) != want || result[a].ID != source.ID {
			t.Fatal("重复绑定或原应用运行标识变化")
		}
		return result
	}
	before := load(3)
	link(reader, definition, "", 1, []string{d}, http.StatusOK)
	edit := performJSONRequest(t, router, http.MethodPut, "/api/v1/workflow-templates/"+definition, map[string]any{
		"revision": 1, "name": "多应用发布新版", "schema_version": 1, "activate": true, "source": source.Source, "stages": source.Stages,
	}, admin)
	if edit.Code != http.StatusOK {
		t.Fatalf("更新流水线失败 %d %.300s", edit.Code, edit.Body.String())
	}
	for _, w := range load(4) {
		if w.Name != "多应用发布新版" || w.WorkflowTemplateRevision != 2 {
			t.Fatal("关联应用没有同步新版本")
		}
	}
	unlink := performJSONRequest(t, router, http.MethodDelete, "/api/v1/applications/"+b+"/workflows/"+before[b].ID, nil, admin)
	if unlink.Code < 200 || unlink.Code >= 300 {
		t.Fatalf("解除关联失败 %d %.240s", unlink.Code, unlink.Body.String())
	}
	after := load(3)
	if after[b].ID != "" || after[c].ID != before[c].ID || after[d].ID == "" {
		t.Fatal("解除关联影响了其他应用")
	}
	// 新建应用的业务写入失败时，原始配置也不应被拆出或被改名。
	independent := source
	independent.ID = "separate-flow"
	independent.RowID = 0
	independent.ApplicationID = b
	if err := db.Create(&independent).Error; err != nil {
		t.Fatal(err)
	}
	create := func(name string, status int) {
		t.Helper()
		r := performJSONRequest(t, router, http.MethodPost, "/api/v1/applications", map[string]any{
			"name": name, "repository_id": repo, "source_workflow": map[string]any{"id": independent.ID, "application_id": b, "revision": 3},
		}, admin)
		if r.Code != status {
			t.Fatalf("新建并关联应用失败 %d %.300s", r.Code, r.Body.String())
		}
	}
	create("first", http.StatusConflict)
	create("fifth", http.StatusCreated)
	if err := db.First(&independent, "uuid = ?", independent.ID).Error; err != nil || independent.WorkflowTemplateID == "" || independent.WorkflowTemplateID == definition {
		t.Fatal("新建应用关联错误", err)
	}
}
