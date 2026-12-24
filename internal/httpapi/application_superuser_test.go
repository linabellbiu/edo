package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"edo/internal/applicationassignment"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/pipeline"
)

func TestSuperuserApplicationHTTPRequiresSwitchToOwnerProject(t *testing.T) {
	f, admin, owner := newApplicationSharingFixture(t)
	repositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "superuser-owner-repository")
	alternateRepositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "superuser-alternate-repository")
	applicationID := createApplicationForDepartmentTest(t, f.router, admin, "superuser_application", repositoryID)
	assignment := model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: applicationID, TargetProjectID: f.project.ID, CreatedBy: f.admin.ID, CreatedAt: time.Now().UTC()}
	if err := f.db.Create(&assignment).Error; err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		target := deliveryVariableProjectRequest(t, f, admin, method, path, f.project.ID, payload)
		if target.Code != http.StatusNotFound {
			t.Fatalf("分配应用后超管仍能跨项目操作: %s %s 状态 %d", method, path, target.Code)
		}
		return deliveryVariableProjectRequest(t, f, admin, method, path, owner, payload)
	}
	assertStatus := func(response *httptest.ResponseRecorder, expected int) {
		t.Helper()
		if response.Code != expected {
			t.Fatalf("超管切回来源项目后操作失败: got=%d want=%d body=%s", response.Code, expected, response.Body.String())
		}
	}
	path := "/applications/" + applicationID
	assignments := request(http.MethodGet, path+"/project-assignments", nil)
	assertStatus(assignments, http.StatusOK)
	var snapshot applicationassignment.Snapshot
	if err := json.Unmarshal(assignments.Body.Bytes(), &snapshot); err != nil || snapshot.Application.OwnerProject.ID != owner || len(snapshot.AssignedProjectIDs) != 1 || snapshot.AssignedProjectIDs[0] != f.project.ID {
		t.Fatalf("超管分配入口丢失真实应用归属: %s err=%v", assignments.Body.String(), err)
	}
	assertStatus(request(http.MethodPut, path+"/project-assignments", map[string]any{
		"project_ids": []string{f.project.ID}, "revision": snapshot.Revision,
	}), http.StatusOK)
	assertStatus(request(http.MethodGet, path+"/workflows", nil), http.StatusOK)
	assertStatus(request(http.MethodPut, path, map[string]any{
		"name": "superuser_updated", "repository_id": alternateRepositoryID, "poll_interval_seconds": 60,
	}), http.StatusOK)
	var stored model.Application
	if err := f.db.First(&stored, "uuid = ?", applicationID).Error; err != nil || stored.ProjectID != owner || stored.RepositoryID != alternateRepositoryID || stored.Name != "superuser_updated" {
		t.Fatalf("超管修改没有准确保留应用归属: %+v err=%v", stored, err)
	}

	buildResponse := deliveryVariableProjectRequest(t, f, admin, http.MethodPost, "/build-plans", owner, map[string]any{
		"name": "超管原项目构建方案", "kind": "script", "script": "printf app > app.tar", "artifact_path": "app.tar",
	})
	assertStatus(buildResponse, http.StatusCreated)
	var build struct {
		BuildPlan model.BuildPlan `json:"build_plan"`
	}
	if err := json.Unmarshal(buildResponse.Body.Bytes(), &build); err != nil || build.BuildPlan.ID == "" {
		t.Fatalf("构建方案响应无效: %s err=%v", buildResponse.Body.String(), err)
	}
	created := request(http.MethodPost, path+"/delivery-workflows", map[string]any{
		"kind": "script", "name": "超管在本项目新增关联", "build_plan_id": build.BuildPlan.ID,
		"target": map[string]any{"name": "超管部署位置", "platform": "ssh", "environment_id": "httpapi-deployment-environment", "host_id": "httpapi-deployment-host"},
	})
	assertStatus(created, http.StatusCreated)
	var workflow pipeline.WorkflowResult
	if err := json.Unmarshal(created.Body.Bytes(), &workflow); err != nil || workflow.Workflow == nil || workflow.Workflow.ProjectID != owner {
		t.Fatalf("新增关联没有使用原项目资源: %s err=%v", created.Body.String(), err)
	}
	assertStatus(request(http.MethodDelete, path, nil), http.StatusNoContent)
	if err := f.db.Unscoped().First(&stored, "uuid = ?", applicationID).Error; err != nil || !stored.DeletedAt.Valid {
		t.Fatalf("超管没有删除准确应用: %+v err=%v", stored, err)
	}
	var deletion model.AuditLog
	if err := f.db.Where("action = ? AND resource_id = ? AND result = ?", "application.delete", applicationID, model.AuditSucceeded).First(&deletion).Error; err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err := json.Unmarshal(deletion.Metadata, &metadata); err != nil || deletion.ProjectID != owner || deletion.ActorUserID == nil || *deletion.ActorUserID != f.admin.ID || metadata["owner_project_id"] != owner || metadata["access_project_id"] != owner {
		t.Fatalf("超管删除应用审计丢失实际访问范围: %+v metadata=%+v err=%v", deletion, metadata, err)
	}
}

func TestSuperuserApplicationAuthorizationRejectsRevokedIdentity(t *testing.T) {
	for _, revoke := range []string{"is_superuser", "is_active"} {
		t.Run(revoke, func(t *testing.T) {
			f, admin, owner := newApplicationSharingFixture(t)
			repositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "superuser-revocation-repository")
			applicationID := createApplicationForDepartmentTest(t, f.router, admin, "superuser_revocation", repositoryID)
			if response := deliveryVariableProjectRequest(t, f, admin, http.MethodGet, "/applications/"+applicationID+"/workflows", f.project.ID, nil); response.Code != http.StatusNotFound {
				t.Fatalf("超管未切换到来源项目即读取了未分配应用: %d", response.Code)
			}
			ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{
				UserID: f.admin.ID, ProjectID: owner, DepartmentID: f.admin.DepartmentID, AllDepartments: true,
			})
			resource, err := f.deps.Pipelines.ResolveApplicationResourceAccess(ctx, applicationID)
			if err != nil || !resource.Superuser {
				t.Fatalf("超管在来源项目解析应用失败: %+v err=%v", resource, err)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/applications/"+applicationID+"/workflows", nil).WithContext(ctx)
			c.Request.AddCookie(admin)
			c.Set(currentUserKey, f.admin)
			c.Set(applicationResourceAccessKey, resource)
			authorized := applicationRequestAuthorization(f.deps, c, "application.read")
			if err := authorized(ctx); err != nil {
				t.Fatalf("撤权前超管授权失败: %v", err)
			}
			if err := f.db.Model(&model.User{}).Where("uuid = ?", f.admin.ID).Update(revoke, false).Error; err != nil {
				t.Fatal(err)
			}
			if f.deps.Pipelines.CheckApplicationResourceAccess(ctx, resource, "application.read") {
				t.Fatal("撤权后仍信任先前解析的管理员资源证明")
			}
			if err := authorized(ctx); err == nil {
				t.Fatal("撤权后仍允许先前打开的持续授权入口")
			}
			response := deliveryVariableProjectRequest(t, f, admin, http.MethodDelete, "/applications/"+applicationID, owner, nil)
			if response.Code != http.StatusUnauthorized && response.Code != http.StatusForbidden && response.Code != http.StatusNotFound {
				t.Fatalf("撤权后旧会话仍允许删除: %d %s", response.Code, response.Body.String())
			}
			var stored model.Application
			if err := f.db.First(&stored, "uuid = ?", applicationID).Error; err != nil {
				t.Fatalf("撤权后修改了原应用: %v", err)
			}
		})
	}
}
