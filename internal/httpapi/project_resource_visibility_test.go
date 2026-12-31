package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/projectresource"
)

func TestProjectResourceVisibilityHTTPHidesRemovedResourcesAndGuardsDirectWrites(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, storage *gorm.DB) {
		value.ProjectResources = projectresource.New(storage, value.Access, value.Logger)
		deps, db = *value, storage
	})
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	projectID := database.DefaultProjectID(database.DefaultDepartmentID)
	removedID := createRepositoryForDepartmentTest(t, router, admin, "removed-project-repository")
	visibleID := createRepositoryForDepartmentTest(t, router, admin, "visible-project-repository")
	roleID := createRoleForHTTPTest(t, router, admin, "resource-association-operator", []string{"repository.read", "repository.update", "repository.delete"})
	createUserForHTTPTest(t, router, admin, "resource_association_operator", database.DefaultDepartmentID, []string{roleID})
	operator := loginForDepartmentTest(t, router, "resource_association_operator")
	exclusion := model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: projectID, ResourceKind: "repository", ResourceID: removedID, IsRemoved: true, CreatedBy: "test"}
	if err := db.Create(&exclusion).Error; err != nil {
		t.Fatal(err)
	}
	for _, actor := range []*http.Cookie{operator, admin} {
		response := performJSONRequest(t, router, http.MethodGet, "/api/v1/repositories", nil, actor)
		if response.Code != http.StatusOK {
			t.Fatalf("资源列表读取失败: %d %s", response.Code, response.Body.String())
		}
		var body struct {
			Repositories []struct{ ID string } `json:"repositories"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || len(body.Repositories) != 1 || body.Repositories[0].ID != visibleID {
			t.Fatalf("列表必须仅保留关联资源: %s err=%v", response.Body.String(), err)
		}
	}
	for _, request := range []struct{ method, suffix string }{
		{http.MethodPost, "/test"}, {http.MethodPut, ""}, {http.MethodPatch, "/status"}, {http.MethodDelete, ""},
	} {
		response := performJSONRequest(t, router, request.method, "/api/v1/repositories/"+removedID+request.suffix, map[string]any{"active": false}, operator)
		if response.Code != http.StatusNotFound {
			t.Fatalf("已移除关联的普通成员不应通过准确地址继续操作: method=%s suffix=%s code=%d body=%s", request.method, request.suffix, response.Code, response.Body.String())
		}
	}
	response := performJSONRequest(t, router, http.MethodPatch, "/api/v1/repositories/"+removedID+"/status", map[string]any{"active": false}, admin)
	if response.Code != http.StatusNoContent {
		t.Fatalf("系统超管仍可直接管理准确原资源: %d %s", response.Code, response.Body.String())
	}
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: projectID, DepartmentID: database.DefaultDepartmentID})
	stored, err := deps.Repositories.Find(ctx, removedID)
	if err != nil || stored.ProjectID != projectID || stored.IsActive {
		t.Fatalf("移除关联不能删除或迁移构建仍使用的原仓库: %+v err=%v", stored, err)
	}
	if err := db.Model(&exclusion).Update("is_removed", false).Error; err != nil {
		t.Fatal(err)
	}
	response = performJSONRequest(t, router, http.MethodPatch, "/api/v1/repositories/"+removedID+"/status", map[string]any{"active": true}, operator)
	if response.Code != http.StatusNoContent {
		t.Fatalf("恢复关联后应继续使用原资源及独立动作权限: %d %s", response.Code, response.Body.String())
	}
}

func TestProjectResourceAssociationProofRechecksRemovalAndCurrentIdentity(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, storage *gorm.DB) {
		value.ProjectResources = projectresource.New(storage, value.Access, value.Logger)
		deps, db = *value, storage
	})
	t.Cleanup(cleanup)
	adminCookie := loginForDepartmentTest(t, router, "admin")
	repositoryID := createRepositoryForDepartmentTest(t, router, adminCookie, "association-proof-repository")
	admin, err := deps.Accounts.FindByUsername(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	projectID := database.DefaultProjectID(admin.DepartmentID)
	roleID := createRoleForHTTPTest(t, router, adminCookie, "association-proof-reader", []string{"repository.read"})
	createUserForHTTPTest(t, router, adminCookie, "association_proof_reader", database.DefaultDepartmentID, []string{roleID})
	userCookie := loginForDepartmentTest(t, router, "association_proof_reader")
	user, err := deps.Accounts.FindByUsername(t.Context(), "association_proof_reader")
	if err != nil {
		t.Fatal(err)
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: user.ID, ProjectID: projectID, DepartmentID: admin.DepartmentID})
	proof := projectResourceAssociationProof{ProjectID: projectID, Kind: "repository", ID: repositoryID}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/repositories/"+repositoryID+"/test", nil).WithContext(ctx)
	c.Request.AddCookie(userCookie)
	c.Set(currentUserKey, user)
	c.Set(projectResourceAssociationKey, proof)
	authorized := requestAuthorization(deps, c, "repository.read")
	if err := authorized(ctx); err != nil {
		t.Fatalf("移除前有效会话应通过持续授权: %v", err)
	}
	if err := currentProjectResourceAssociation(ctx, deps, user, proof); err != nil {
		t.Fatalf("准确关联在移除前应可用: %v", err)
	}
	if err := db.Create(&model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: projectID, ResourceKind: proof.Kind, ResourceID: proof.ID, IsRemoved: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := currentProjectResourceAssociation(ctx, deps, user, proof); !errors.Is(err, errRequestAuthorizationDenied) {
		t.Fatalf("持续鉴权必须重新核对关联，不能复用已通过的证明: %v", err)
	}
	if err := authorized(ctx); !errors.Is(err, errRequestAuthorizationDenied) {
		t.Fatalf("已打开的请求持续授权也必须在移除后立即失效: %v", err)
	}
	adminContext := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: admin.ID, ProjectID: projectID, DepartmentID: admin.DepartmentID})
	if err := currentProjectResourceAssociation(adminContext, deps, admin, proof); err != nil {
		t.Fatalf("有效超管可管理已移除关联的原资源: %v", err)
	}
	demoted := *admin
	demoted.IsSuperuser = false
	if err := currentProjectResourceAssociation(adminContext, deps, &demoted, proof); !errors.Is(err, errRequestAuthorizationDenied) {
		t.Fatalf("调用方重新读取的降权身份不能继续使用原超管绕过: %v", err)
	}
	inactive := *admin
	inactive.IsActive = false
	if err := currentProjectResourceAssociation(adminContext, deps, &inactive, proof); !errors.Is(err, errRequestAuthorizationDenied) {
		t.Fatalf("停用超管必须立即失效: %v", err)
	}
	if err := currentProjectResourceAssociation(ctx, deps, admin, proof); !errors.Is(err, errRequestAuthorizationDenied) {
		t.Fatalf("资源证明不能替换最初操作者: %v", err)
	}
}

func TestProjectResourceRoutesUseDeclaredRootParameters(t *testing.T) {
	if resource, key, ok := projectResourceRouteFor("/api/v1/hosts/bandwidth"); !ok || resource.kind != "host" || key != "" {
		t.Fatal("带宽管理目录应遵守主机列表的项目可见范围")
	}
	for _, resource := range projectResourceRoutes {
		listed, parameter, matched := projectResourceRouteFor("/api/v1" + resource.path)
		if !matched || listed.kind != resource.kind || projectResourceTable(listed.kind) == "" || parameter != "" {
			t.Fatalf("根资源列表映射缺失: %+v", resource)
		}
		item, parameter, matched := projectResourceRouteFor("/api/v1" + resource.path + "/:id/status")
		if !matched || item.kind != resource.kind || parameter != "id" {
			t.Fatalf("准确资源参数映射缺失: %+v", resource)
		}
	}
	for _, path := range []string{
		"/api/v1/repositories/test", "/api/v1/repositories/exists", "/api/v1/hosts/workflows", "/api/v1/workflow-templates/validate",
		"/api/v1/applications/:id/workflows", "/api/v1/pipeline-runs/:id/logs/ws", "/api/v1/artifacts/:id/download",
		"/api/v1/projects/:id/resources", "/api/v1/projects/:id/resources/:kind/:resource_id/association",
	} {
		if _, _, matched := projectResourceRouteFor(path); matched {
			t.Fatalf("不能把静态操作、应用或派生资源误认成根资源编号: %s", path)
		}
	}
	for _, terminal := range []struct{ path, kind, parameter string }{
		{"/api/v1/terminals/hosts/:host_id/ws", "host", "host_id"},
		{"/api/v1/terminals/docker/:endpoint_id/containers/:container_id/ws", "docker_endpoint", "endpoint_id"},
		{"/api/v1/terminals/kubernetes/:cluster_id/namespaces/:namespace/pods/:pod/containers/:container/ws", "cluster", "cluster_id"},
	} {
		resource, parameter, matched := projectResourceRouteFor(terminal.path)
		if !matched || resource.kind != terminal.kind || parameter != terminal.parameter {
			t.Fatalf("终端入口必须冻结准确宿主资源: %+v", terminal)
		}
	}
}

func TestProjectResourceAccessRestrictsBodySelectedHostsBeforePreparation(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	_, cleanup := newAuthTestRouter(t, func(value *Dependencies, storage *gorm.DB) {
		value.ProjectResources = projectresource.New(storage, value.Access, value.Logger)
		deps, db = *value, storage
	})
	t.Cleanup(cleanup)
	projectID := database.DefaultProjectID(database.DefaultDepartmentID)
	const hostID = "httpapi-deployment-host"
	if err := db.Create(&model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: projectID, ResourceKind: "host", ResourceID: hostID, IsRemoved: true}).Error; err != nil {
		t.Fatal(err)
	}
	for _, superuser := range []bool{false, true} {
		t.Run(map[bool]string{false: "普通成员", true: "系统超管"}[superuser], func(t *testing.T) {
			prepared := false
			router := gin.New()
			router.Use(func(c *gin.Context) {
				user := &model.User{ID: "test-body-operator", IsActive: true, IsSuperuser: superuser}
				c.Set(currentUserKey, user)
				ctx := database.WithDepartmentScope(c.Request.Context(), database.DepartmentScope{UserID: user.ID, ProjectID: projectID, DepartmentID: database.DefaultDepartmentID})
				c.Request = c.Request.WithContext(ctx)
				c.Next()
			})
			router.Use(projectResourceAccess(deps))
			router.POST("/api/v1/kubernetes/k3s/installations", func(c *gin.Context) {
				var input struct {
					HostID string `json:"host_id"`
				}
				if err := c.ShouldBindJSON(&input); err != nil {
					c.Status(http.StatusBadRequest)
					return
				}
				var host model.Host
				if err := db.WithContext(c.Request.Context()).First(&host, "uuid = ?", input.HostID).Error; err != nil {
					c.Status(http.StatusNotFound)
					return
				}
				prepared = true
				c.Status(http.StatusOK)
			})
			request := httptest.NewRequest(http.MethodPost, "/api/v1/kubernetes/k3s/installations", bytes.NewBufferString(`{"host_id":"`+hostID+`"}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if superuser {
				if response.Code != http.StatusOK || !prepared {
					t.Fatalf("系统超管仍可准确准备原资源: status=%d prepared=%v", response.Code, prepared)
				}
			} else if response.Code != http.StatusNotFound || prepared {
				t.Fatalf("不能在非根资源路由用正文主机编号绕过已移除的项目关联: status=%d prepared=%v", response.Code, prepared)
			}
		})
	}
}

func TestProjectResourceVisibilityHTTPPreventsNewApplicationFromReusingRemovedResources(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, storage *gorm.DB) {
		value.ProjectResources = projectresource.New(storage, value.Access, value.Logger)
		db = storage
	})
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	projectID := database.DefaultProjectID(database.DefaultDepartmentID)
	removedRepositoryID := createRepositoryForDepartmentTest(t, router, admin, "removed-new-application-repository")
	visibleRepositoryID := createRepositoryForDepartmentTest(t, router, admin, "retained-new-application-repository")
	template := model.ReleaseWorkflowTemplate{ID: uuid.NewString(), Name: "已移除的公共流水线", SchemaVersion: model.WorkflowSchemaVersion,
		ProjectID: projectID, DepartmentID: database.DefaultDepartmentID,
		Source: model.WorkflowNode{ID: "trigger", Name: "源码", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Branch: "main", Events: []string{"manual"}}},
		Stages: []model.WorkflowStage{{ID: "build-stage", Name: "构建", Tasks: []model.WorkflowNode{{ID: "build", Name: "构建", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{InlineBuild: &model.BuildPlan{Kind: model.BuildPlanScript, Script: "printf app > app.tar", ArtifactPath: "app.tar", WorkingDirectory: ".", RuntimeImage: model.DefaultRuntimeImage, TimeoutSeconds: 30}}}}}},
	}
	if err := db.Create(&template).Error; err != nil {
		t.Fatal(err)
	}
	for _, exclusion := range []model.ProjectResourceExclusion{
		{ID: uuid.NewString(), ProjectID: projectID, ResourceKind: "repository", ResourceID: removedRepositoryID, IsRemoved: true},
		{ID: uuid.NewString(), ProjectID: projectID, ResourceKind: "workflow_template", ResourceID: template.ID, IsRemoved: true},
	} {
		if err := db.Create(&exclusion).Error; err != nil {
			t.Fatal(err)
		}
	}
	roleID := createRoleForHTTPTest(t, router, admin, "new-application-association-operator", []string{"application.create", "application.read", "repository.read", "workflow.read"})
	createUserForHTTPTest(t, router, admin, "new_app_association_op", database.DefaultDepartmentID, []string{roleID})
	operator := loginForDepartmentTest(t, router, "new_app_association_op")
	for _, input := range []map[string]any{
		{"name": "removed_repository_app", "repository_id": removedRepositoryID, "poll_interval_seconds": 60},
		{"name": "removed_template_app", "repository_id": visibleRepositoryID, "workflow_template_id": template.ID, "poll_interval_seconds": 60},
	} {
		response := performJSONRequest(t, router, http.MethodPost, "/api/v1/applications", input, operator)
		if response.Code != http.StatusBadRequest && response.Code != http.StatusNotFound {
			t.Fatalf("不能借新建应用重新引用已移除资源: input=%s status=%d body=%s", input["name"], response.Code, response.Body.String())
		}
		var count int64
		if err := db.Model(&model.Application{}).Where("name = ?", input["name"]).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("拒绝新引用时不能留下应用记录: count=%d err=%v", count, err)
		}
	}
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/applications", map[string]any{"name": "retained_repository_app", "repository_id": visibleRepositoryID, "poll_interval_seconds": 60}, operator)
	if response.Code != http.StatusCreated {
		t.Fatalf("普通成员仍可使用有效项目资源创建应用: %d %s", response.Code, response.Body.String())
	}
}
