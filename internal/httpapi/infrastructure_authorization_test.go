package httpapi

import (
	"bytes"
	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/infrastructure"
	"edo/internal/model"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectHostCandidatesAndPlanUseSameSuperuserScope(t *testing.T) {
	f := &streamBoundaryFixture{}
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		deps.ProjectInfrastructure = infrastructure.New(db, deps.Access, deps.Logger, "http-test-signature")
		f.deps, f.db = *deps, db
	})
	defer cleanup()
	f.router = router
	admin := loginForDepartmentTest(t, router, "admin")
	department := model.Department{ID: uuid.NewString(), Name: "项目所在部门", IsActive: true}
	project := model.Project{ID: uuid.NewString(), Name: "普通部署项目", DepartmentID: department.ID, IsActive: true}
	for _, row := range []any{&department, &project} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 夹具中的 SSH 主机和主机组位于默认部门，项目位于其他部门。
	response := deliveryVariableProjectRequest(t, f, admin, http.MethodGet, "/deployment-plans/infrastructure-options", project.ID, nil)
	var options infrastructure.Candidates
	if err := json.Unmarshal(response.Body.Bytes(), &options); err != nil || response.Code != http.StatusOK {
		t.Fatalf("读取部署主机失败: %d %v", response.Code, err)
	}
	var hostID, groupID string
	for _, group := range options.Environments {
		for _, host := range group.Hosts {
			if host.ID == "httpapi-deployment-host" {
				hostID, groupID = host.ID, group.ID
			}
		}
	}
	if hostID == "" || groupID != "httpapi-deployment-environment" {
		t.Fatal("超管无法在普通项目中选择可用的跨部门主机和所在组")
	}
	payload := map[string]any{
		"name": "跨部门主机方案", "kind": "script", "script": "printf ok", "timeout_seconds": 120,
		"deployment_target": map[string]any{"name": "执行主机", "platform": "ssh", "environment_id": groupID, "host_ids": []string{hostID}},
	}
	saved := deliveryVariableProjectRequest(t, f, admin, http.MethodPost, "/deployment-plans", project.ID, payload)
	if saved.Code != http.StatusCreated {
		t.Fatalf("候选中的执行主机无法保存: %d %s", saved.Code, saved.Body.String())
	}
	var plan model.DeploymentPlan
	if err := f.db.First(&plan, "uuid = ?", operationsID(t, saved, "deployment_plan")).Error; err != nil || plan.ProjectID != project.ID || plan.DepartmentID != department.ID {
		t.Fatalf("部署方案未保留当前项目和部门: %v", err)
	}
	var target model.DeploymentTarget
	if err := f.db.First(&target, "uuid = ?", plan.DeploymentTargetID).Error; err != nil || len(target.HostIDs) != 1 || target.HostIDs[0] != hostID {
		t.Fatalf("部署主机选择不一致: %v", err)
	}
}

func TestProjectInfrastructureAuthorizationHTTPAuditAndConflict(t *testing.T) {
	f := &streamBoundaryFixture{}
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		deps.ProjectInfrastructure = infrastructure.New(db, deps.Access, deps.Logger, "http-test-signature")
		f.deps, f.db = *deps, db
	})
	defer cleanup()
	f.router = router
	admin := loginForDepartmentTest(t, router, "admin")
	var actor model.User
	if e := f.db.First(&actor, "username = ?", "admin").Error; e != nil {
		t.Fatal(e)
	}
	project := database.DefaultProjectID(actor.DepartmentID)
	host := model.Host{ID: uuid.NewString(), Name: "精确授权主机", DepartmentID: actor.DepartmentID, IsActive: true}
	if e := f.db.Create(&host).Error; e != nil {
		t.Fatal(e)
	}
	path := "/projects/" + project + "/infrastructure-authorization"
	response := deliveryVariableProjectRequest(t, f, admin, http.MethodGet, path, project, nil)
	if response.Code != 200 {
		t.Fatalf("预览失败: %d %s", response.Code, response.Body.String())
	}
	var preview infrastructure.Catalog
	if e := json.Unmarshal(response.Body.Bytes(), &preview); e != nil {
		t.Fatal(e)
	}
	if preview.Mode != "inherited" {
		t.Fatal(preview)
	}
	body := map[string]any{"revision": preview.Revision, "hosts": []string{host.ID}, "clusters": []any{}}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodPut, path, project, body)
	if response.Code != 204 {
		t.Fatalf("启用失败: %d %s", response.Code, response.Body.String())
	}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodPut, path, project, body)
	if response.Code != 409 {
		t.Fatalf("旧预览应冲突: %d %s", response.Code, response.Body.String())
	}
	var count int64
	if e := f.db.Model(&model.AuditLog{}).Where("action = ? AND resource_type = ? AND resource_id = ? AND result = ?", access.PermissionProjectResourceAssign, "project_infrastructure_authorization", project, model.AuditSucceeded).Count(&count).Error; e != nil || count != 1 {
		t.Fatalf("成功审计不准确: %d %v", count, e)
	}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodGet, "/deployment-plans/infrastructure-options", project, nil)
	if response.Code != 200 {
		t.Fatalf("实际候选路由未接入: %d %s", response.Code, response.Body.String())
	}
	var result infrastructure.Candidates
	if e := json.Unmarshal(response.Body.Bytes(), &result); e != nil || len(result.Hosts) == 0 {
		t.Fatalf("超管应读到当前项目候选: %v %s", e, response.Body.String())
	}
}

func TestPipelineInfrastructureFailuresKeepSafeStatusAndInternalDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		status int
		code   string
	}{{"明确拒绝", infrastructure.ErrDenied, http.StatusForbidden, "project_infrastructure_denied"}, {"查询故障", infrastructure.ErrUnavailable, http.StatusServiceUnavailable, "project_infrastructure_unavailable"}} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			h := pipelineHandler{logger: slog.New(slog.NewJSONHandler(&logs, nil))}
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/workflows/test", nil)
			const canary = "ONLY_INTERNAL_DATABASE_ADDRESS_AND_STACK_CANARY"
			h.writeError(c, "test_infrastructure_error", errors.Join(tc.cause, errors.New(canary)))
			if response.Code != tc.status || strings.Contains(response.Body.String(), canary) {
				t.Fatalf("状态或脱敏错误: %d %s", response.Code, response.Body.String())
			}
			var result errorResponse
			if e := json.Unmarshal(response.Body.Bytes(), &result); e != nil || result.Code != tc.code || result.Message != tc.cause.Error() {
				t.Fatalf("错误映射不稳定: %+v %v", result, e)
			}
			if !strings.Contains(logs.String(), canary) || !strings.Contains(logs.String(), "test_infrastructure_error") {
				t.Fatalf("未记录真实内部诊断: %s", logs.String())
			}
		})
	}
}
