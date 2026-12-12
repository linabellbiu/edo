package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"edo/internal/database"
	"edo/internal/pipeline"
	"gorm.io/gorm"
)

func TestDefaultProjectDeliveryDraftOperationResources(t *testing.T) {
	var service *pipeline.Service
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, _ *gorm.DB) { service = deps.Pipelines })
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	repoID := createRepositoryForDepartmentTest(t, router, admin, "delivery-catalog")
	created := performJSONRequest(t, router, http.MethodPost, "/api/v1/applications", map[string]any{"name": "delivery_catalog", "repository_id": repoID, "empty_workflow": true}, admin)
	var app struct{ Application struct{ ID string } }
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &app) != nil || app.Application.ID == "" {
		t.Fatal(created.Code, created.Body.String())
	}
	path := "/api/v1/applications/" + app.Application.ID
	result := performJSONRequest(t, router, http.MethodPost, path+"/workflows", map[string]any{"preset_key": "docker-compose", "draft": true}, admin)
	var workflow pipeline.WorkflowResult
	if result.Code != http.StatusCreated || json.Unmarshal(result.Body.Bytes(), &workflow) != nil || workflow.Workflow == nil || workflow.Workflow.ApplicationID != app.Application.ID || workflow.Workflow.IsActive {
		t.Fatal(result.Code, result.Body.String())
	}
	response := performJSONRequest(t, router, http.MethodGet, path+"/operation-resources", nil, admin)
	var catalog pipeline.ApplicationOperationResources
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &catalog) != nil {
		t.Fatalf("默认项目创建草稿后读取操作目录失败 %d %s", response.Code, response.Body.String())
	}
	if catalog.ApplicationID != app.Application.ID || catalog.OwnerProjectID != database.DefaultProjectID(database.DefaultDepartmentID) || catalog.AccessProjectID != catalog.OwnerProjectID || len(catalog.Repositories) != 1 || catalog.Repositories[0]["id"] != repoID {
		t.Fatalf("草稿的项目或代码仓库归属不匹配 %+v", catalog)
	}
	// 交付鉴权未注入时继续拒绝需要读取基础设施的操作，测试环境不能绕过生产校验。
	service.ConfigureDeliveryAccess(nil)
	denied := performJSONRequest(t, router, http.MethodGet, path+"/operation-resources", nil, admin)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("缺少交付鉴权仍然返回了资源 %d", denied.Code)
	}
}
