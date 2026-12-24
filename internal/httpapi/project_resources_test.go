package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/projectresource"
)

func projectResourceHTTPFixture(t *testing.T) (*streamBoundaryFixture, *http.Cookie, string) {
	t.Helper()
	f := &streamBoundaryFixture{}
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		deps.ProjectResources = projectresource.New(db, deps.Access, deps.Logger)
		f.deps, f.db = *deps, db
	})
	t.Cleanup(cleanup)
	f.router = router
	var err error
	f.admin, err = f.deps.Accounts.FindByUsername(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	admin := loginForDepartmentTest(t, router, "admin")
	f.user, err = f.deps.Accounts.CreateUser(t.Context(), "project_resource_reader", "资源成员", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	f.project, err = f.deps.Access.CreateProject(t.Context(), f.admin, "资源管理目标", "", f.admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	f.cookie = loginForDepartmentTest(t, router, f.user.Username)
	return f, admin, database.DefaultProjectID(f.admin.DepartmentID)
}
func projectResourceHTTPList(t *testing.T, f *streamBoundaryFixture, cookie *http.Cookie, projectID, header, kind string, removed bool) projectresource.Catalog {
	t.Helper()
	path := "/projects/" + projectID + "/resources?kind=" + kind
	if removed {
		path += "&include_removed=true"
	}
	response := deliveryVariableProjectRequest(t, f, cookie, http.MethodGet, path, header, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("读取项目资源失败: %d %s", response.Code, response.Body.String())
	}
	var result projectresource.Catalog
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.ProjectID != projectID {
		t.Fatalf("资源范围无效: %s %v", response.Body.String(), err)
	}
	return result
}
func projectResourceHTTPItem(t *testing.T, catalog projectresource.Catalog, id string) projectresource.Item {
	t.Helper()
	for _, item := range catalog.Resources {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("目录遗漏资源 %s: %+v", id, catalog)
	return projectresource.Item{}
}
func projectResourceHTTPSet(t *testing.T, f *streamBoundaryFixture, cookie *http.Cookie, projectID, header string, item projectresource.Item, associated bool) *httptest.ResponseRecorder {
	t.Helper()
	return deliveryVariableProjectRequest(t, f, cookie, http.MethodPut, "/projects/"+projectID+"/resources/"+item.Kind+"/"+item.ID+"/association", header, map[string]any{"associated": associated, "revision": item.Revision})
}

func TestProjectResourcesHTTPDefaultOwnerRemovalRestoreAndAtomicAudit(t *testing.T) {
	f, admin, owner := projectResourceHTTPFixture(t)
	repoID := createRepositoryForDepartmentTest(t, f.router, admin, "project-resource-owner-repository")
	appID := createApplicationForDepartmentTest(t, f.router, admin, "resource_owner_application", repoID)
	path := "/projects/" + owner + "/resources?kind=repository"
	if missing := deliveryVariableProjectRequest(t, f, admin, http.MethodGet, path, "", nil); missing.Code != http.StatusBadRequest {
		t.Fatalf("未选项目时不能沿用路径中的项目: %d %s", missing.Code, missing.Body.String())
	}
	if mismatch := deliveryVariableProjectRequest(t, f, admin, http.MethodGet, path, f.project.ID, nil); mismatch.Code != http.StatusForbidden || strings.Contains(mismatch.Body.String(), repoID) {
		t.Fatalf("超管跨当前项目读取资源: %d %s", mismatch.Code, mismatch.Body.String())
	}
	before := projectResourceHTTPList(t, f, admin, owner, owner, "repository", false)
	original := projectResourceHTTPItem(t, before, repoID)
	if mismatch := projectResourceHTTPSet(t, f, admin, owner, f.project.ID, original, false); mismatch.Code != http.StatusForbidden {
		t.Fatalf("超管跨当前项目变更资源: %d %s", mismatch.Code, mismatch.Body.String())
	}
	response := projectResourceHTTPSet(t, f, admin, owner, owner, original, false)
	if response.Code != http.StatusOK {
		t.Fatalf("默认项目应能取消资源关联: %d %s", response.Code, response.Body.String())
	}
	var removed struct {
		Resource projectresource.Item `json:"resource"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &removed); err != nil || removed.Resource.Association != "removed" {
		t.Fatalf("移除响应无效: %s %v", response.Body.String(), err)
	}
	visible := projectResourceHTTPList(t, f, admin, owner, owner, "repository", false)
	if visible.Total != 0 {
		t.Fatalf("移除后还在关联目录: %+v", visible)
	}
	recovery := projectResourceHTTPList(t, f, admin, owner, owner, "repository", true)
	toRestore := projectResourceHTTPItem(t, recovery, repoID)
	if toRestore.Association != "removed" || toRestore.Revision == original.Revision {
		t.Fatalf("已移除目录缺少恢复版本: %+v", toRestore)
	}
	var app model.Application
	var repo model.GitRepository
	if err := f.db.First(&app, "uuid = ?", appID).Error; err != nil || app.ProjectID != owner || app.RepositoryID != repoID {
		t.Fatalf("移除改变应用依赖: %+v %v", app, err)
	}
	if err := f.db.First(&repo, "uuid = ?", repoID).Error; err != nil || repo.ProjectID != owner {
		t.Fatalf("移除删除或移动原资源: %+v %v", repo, err)
	}
	response = projectResourceHTTPSet(t, f, admin, owner, owner, toRestore, true)
	if response.Code != http.StatusOK {
		t.Fatalf("默认项目恢复关联失败: %d %s", response.Code, response.Body.String())
	}
	response = projectResourceHTTPSet(t, f, admin, owner, owner, original, false)
	if response.Code != http.StatusConflict {
		t.Fatalf("旧确认在恢复后重新有效: %d %s", response.Code, response.Body.String())
	}
	var audits []model.AuditLog
	if err := f.db.Where("action = ? AND resource_id = ? AND result = ?", access.PermissionProjectResourceAssign, repoID, model.AuditSucceeded).Find(&audits).Error; err != nil || len(audits) != 2 {
		t.Fatalf("关联变更须仅一条事务审计: count=%d %v", len(audits), err)
	}
	for _, entry := range audits {
		if entry.ProjectID != owner || entry.ActorUserID == nil || *entry.ActorUserID != f.admin.ID || !strings.Contains(string(entry.Metadata), owner) {
			t.Fatalf("URL项目身份未进入审计: %+v", entry)
		}
	}
}

func TestProjectResourcesHTTPIndependentPermissionsAndExactAssignmentRemoval(t *testing.T) {
	f, admin, owner := projectResourceHTTPFixture(t)
	repoID := createRepositoryForDepartmentTest(t, f.router, admin, "project-resource-shared-repository")
	appID := createApplicationForDepartmentTest(t, f.router, admin, "resource_shared_application", repoID)
	other, err := f.deps.Access.CreateProject(t.Context(), f.admin, "保留关联项目", "", f.admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	grants := []model.ApplicationProjectAssignment{{ID: uuid.NewString(), ApplicationID: appID, TargetProjectID: f.project.ID, CreatedBy: f.admin.ID, CreatedAt: time.Now()}, {ID: uuid.NewString(), ApplicationID: appID, TargetProjectID: other.ID, CreatedBy: f.admin.ID, CreatedAt: time.Now()}}
	if err := f.db.Create(&grants).Error; err != nil {
		t.Fatal(err)
	}
	readRole := createRoleForHTTPTest(t, f.router, admin, "project-resource-read-only", []string{access.PermissionProjectResourceRead})
	if err := grantProjectRole(t.Context(), f.deps.Access, f.admin, f.project.ID, f.user.ID, readRole); err != nil {
		t.Fatal(err)
	}
	if denied := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, "/projects/"+other.ID+"/resources", other.ID, nil); denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), appID) {
		t.Fatalf("同部门非成员可读取其他项目: %d %s", denied.Code, denied.Body.String())
	}
	if repos := projectResourceHTTPList(t, f, f.cookie, f.project.ID, f.project.ID, "repository", false); repos.Total != 0 {
		t.Fatalf("分配应用带入原项目仓库: %+v", repos)
	}
	catalog := projectResourceHTTPList(t, f, f.cookie, f.project.ID, f.project.ID, "application", false)
	item := projectResourceHTTPItem(t, catalog, appID)
	if item.CanChange || item.Association != "assigned" {
		t.Fatalf("资源读取意外授予管理: %+v", item)
	}
	response := projectResourceHTTPSet(t, f, f.cookie, f.project.ID, f.project.ID, item, false)
	if response.Code != http.StatusForbidden {
		t.Fatalf("读取不能代替取消关联权限: %d %s", response.Code, response.Body.String())
	}
	foreignDept := model.Department{ID: uuid.NewString(), Name: "跨部门项目资源隔离部门"}
	if err := f.db.Create(&foreignDept).Error; err != nil {
		t.Fatal(err)
	}
	foreignProject, err := f.deps.Access.CreateProject(t.Context(), f.admin, "跨部门受保护项目", "", foreignDept.ID)
	if err != nil {
		t.Fatal(err)
	}
	response = deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, "/projects/"+foreignProject.ID+"/resources", f.project.ID, nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("请求头不能改写URL目标项目授权: %d %s", response.Code, response.Body.String())
	}
	assignRole := createRoleForHTTPTest(t, f.router, admin, "project-resource-assigner", []string{access.PermissionProjectResourceRead, access.PermissionProjectResourceAssign})
	if err := grantProjectRole(t.Context(), f.deps.Access, f.admin, f.project.ID, f.user.ID, assignRole); err != nil {
		t.Fatal(err)
	}
	catalog = projectResourceHTTPList(t, f, f.cookie, f.project.ID, f.project.ID, "application", false)
	item = projectResourceHTTPItem(t, catalog, appID)
	response = projectResourceHTTPSet(t, f, f.cookie, f.project.ID, f.project.ID, item, false)
	if response.Code != http.StatusOK {
		t.Fatalf("本项目管理者不能收回自己项目分配: %d %s", response.Code, response.Body.String())
	}
	var kept []model.ApplicationProjectAssignment
	if err := f.db.Where("application_id = ?", appID).Find(&kept).Error; err != nil || len(kept) != 1 || kept[0].ID != grants[1].ID {
		t.Fatalf("取消关联影响其他项目: %+v %v", kept, err)
	}
	if catalog := projectResourceHTTPList(t, f, admin, owner, owner, "application", false); catalog.Total != 1 {
		t.Fatalf("取消分配影响原项目: %+v", catalog)
	}
}

func TestProjectResourcesHTTPApplicationRemovalHidesDerivedEntrypoints(t *testing.T) {
	f, admin, owner := projectResourceHTTPFixture(t)
	repoID := createRepositoryForDepartmentTest(t, f.router, admin, "project-resource-hidden-app-repository")
	appID := createApplicationForDepartmentTest(t, f.router, admin, "resource_hidden_application", repoID)
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: owner, DepartmentID: f.admin.DepartmentID, UserID: f.admin.ID})
	workflows, err := f.deps.Pipelines.ListApplicationWorkflows(ctx, appID)
	if err != nil || len(workflows) == 0 {
		t.Fatalf("应用流水线夹具无效: %v", err)
	}
	run := model.PipelineRun{ID: uuid.NewString(), ApplicationID: appID, WorkflowID: workflows[0].ID, ProjectID: owner, DepartmentID: f.admin.DepartmentID, Status: model.PipelineRunSucceeded, CreatedBy: f.admin.ID, CreatedAt: time.Now()}
	if err := f.db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	role := createRoleForHTTPTest(t, f.router, admin, "project-resource-app-reader", []string{"application.read", "workflow.read", "pipeline_run.read"})
	if err := grantProjectRole(t.Context(), f.deps.Access, f.admin, owner, f.user.ID, role); err != nil {
		t.Fatal(err)
	}
	before := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, "/applications/"+appID+"/workflows", owner, nil)
	if before.Code != http.StatusOK {
		t.Fatalf("移除前应用不可读: %d %s", before.Code, before.Body.String())
	}
	item := projectResourceHTTPItem(t, projectResourceHTTPList(t, f, admin, owner, owner, "application", false), appID)
	response := projectResourceHTTPSet(t, f, admin, owner, owner, item, false)
	if response.Code != http.StatusOK {
		t.Fatalf("取消应用关联失败: %d %s", response.Code, response.Body.String())
	}
	for _, path := range []string{"/applications", "/pipeline-runs", "/workflows"} {
		response := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, path, owner, nil)
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), appID) || strings.Contains(response.Body.String(), run.ID) || strings.Contains(response.Body.String(), workflows[0].ID) {
			t.Fatalf("派生目录未跟随应用移除: path=%s status=%d body=%s", path, response.Code, response.Body.String())
		}
	}
	for _, path := range []string{"/applications/" + appID + "/workflows", "/pipeline-runs/" + run.ID, "/pipeline-runs/" + run.ID + "/logs"} {
		response := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, path, owner, nil)
		if response.Code != http.StatusNotFound {
			t.Fatalf("移除后普通准确入口仍能访问: path=%s status=%d body=%s", path, response.Code, response.Body.String())
		}
	}
	var app model.Application
	if err := f.db.First(&app, "uuid = ?", appID).Error; err != nil || app.ProjectID != owner {
		t.Fatalf("取消关联改变应用原件: %+v %v", app, err)
	}
	var stored model.PipelineRun
	if err := f.db.First(&stored, "uuid = ?", run.ID).Error; err != nil || stored.ProjectID != owner || stored.Status != model.PipelineRunSucceeded {
		t.Fatalf("取消关联改变历史运行: %+v %v", stored, err)
	}
}
