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
	host := model.Host{ID: uuid.NewString(), Name: "项目部门主机", DepartmentID: department.ID, Mode: model.HostModeSSH, IsActive: true}
	for _, row := range []any{&department, &project, &host, &model.HostCapability{HostID: host.ID, Kind: model.HostCapabilitySSH, Status: model.HostCapabilityReady}} {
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
	if len(options.Hosts) != 1 || options.Hosts[0].ID != host.ID || len(options.Environments) != 0 || len(options.Endpoints) != 0 {
		t.Fatalf("其他部门的执行主机在候选中可见: %+v", options)
	}
	const hostID, groupID = "httpapi-deployment-host", "httpapi-deployment-environment"
	payload := map[string]any{
		"name": "跨部门主机方案", "kind": "script", "script": "printf ok", "timeout_seconds": 120,
		"deployment_target": map[string]any{"name": "执行主机", "platform": "ssh", "environment_id": groupID, "host_ids": []string{hostID}},
	}
	saved := deliveryVariableProjectRequest(t, f, admin, http.MethodPost, "/deployment-plans", project.ID, payload)
	if saved.Code != http.StatusBadRequest && saved.Code != http.StatusForbidden && saved.Code != http.StatusUnprocessableEntity {
		t.Fatalf("超管直接提交跨部门主机未被拒绝: %d %s", saved.Code, saved.Body.String())
	}
	for _, resource := range []any{&model.DeploymentPlan{}, &model.DeploymentTarget{}} {
		var n int64
		if err := f.db.Model(resource).Where("project_id = ?", project.ID).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("拒绝跨部门主机后写入了 %T: %d %v", resource, n, err)
		}
	}
	payload["name"] = "同部门主机方案"
	payload["deployment_target"] = map[string]any{"name": "执行主机", "platform": "ssh", "host_ids": []string{host.ID}}
	saved = deliveryVariableProjectRequest(t, f, admin, http.MethodPost, "/deployment-plans", project.ID, payload)
	if saved.Code != http.StatusCreated {
		t.Fatalf("项目部门内的执行主机无法保存: %d %s", saved.Code, saved.Body.String())
	}
	var plan model.DeploymentPlan
	if err := f.db.First(&plan, "uuid = ?", operationsID(t, saved, "deployment_plan")).Error; err != nil || plan.ProjectID != project.ID || plan.DepartmentID != project.DepartmentID {
		t.Fatalf("保存部署方案改变了项目或部门: %v", err)
	}
	var target model.DeploymentTarget
	if err := f.db.First(&target, "uuid = ?", plan.DeploymentTargetID).Error; err != nil || len(target.HostIDs) != 1 || target.HostIDs[0] != host.ID {
		t.Fatalf("保存后未保留所选主机: %v", err)
	}

	// 从项目详情明确添加一台原有主机，再用同一身份保存部署方案。
	path := "/projects/" + project.ID + "/infrastructure-authorization"
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodGet, path, project.ID, nil)
	var preview infrastructure.Catalog
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != http.StatusOK {
		t.Fatalf("获取项目主机授权失败: %d %v", response.Code, err)
	}
	found := false
	for _, option := range preview.AdditionalHosts {
		if option.ID == hostID && !option.Selected && option.Available && option.DepartmentName != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("无法选择已登记的主机: %+v", preview.AdditionalHosts)
	}
	body := map[string]any{"revision": preview.Revision, "hosts": []string{host.ID}, "added_host_ids": []string{hostID}, "clusters": []any{}}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodPut, path, project.ID, body)
	if response.Code != http.StatusNoContent {
		t.Fatalf("添加已有主机失败: %d %s", response.Code, response.Body.String())
	}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodGet, "/deployment-plans/infrastructure-options", project.ID, nil)
	if err := json.Unmarshal(response.Body.Bytes(), &options); err != nil || response.Code != http.StatusOK || len(options.Hosts) != 2 || len(options.Environments) != 0 {
		t.Fatalf("添加主机后部署候选错误: %+v %v", options, err)
	}
	payload["name"] = "已授权的主机方案"
	payload["deployment_target"] = map[string]any{"name": "已添加的执行主机", "platform": "ssh", "host_ids": []string{hostID}}
	saved = deliveryVariableProjectRequest(t, f, admin, http.MethodPost, "/deployment-plans", project.ID, payload)
	if saved.Code != http.StatusCreated {
		t.Fatalf("明确分配后仍无法保存主机方案: %d %s", saved.Code, saved.Body.String())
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

func TestHostProjectAuthorizationHTTP(t *testing.T) {
	f := &streamBoundaryFixture{}
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		deps.ProjectInfrastructure = infrastructure.New(db, deps.Access, deps.Logger, "host-project-http")
		f.deps, f.db = *deps, db
	})
	defer cleanup()
	f.router = router
	admin := loginForDepartmentTest(t, router, "admin")
	dept := model.Department{ID: uuid.NewString(), Name: "项目部门", IsActive: true}
	project := model.Project{ID: uuid.NewString(), Name: "测试项目", DepartmentID: dept.ID, IsActive: true}
	for _, item := range []any{&dept, &project} {
		if err := f.db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	const host = "httpapi-deployment-host"
	path := "/hosts/" + host + "/project-authorization"
	r := deliveryVariableProjectRequest(t, f, admin, http.MethodGet, path, database.GlobalDefaultProjectID(), nil)
	var snapshot infrastructure.HostProjects
	if err := json.Unmarshal(r.Body.Bytes(), &snapshot); err != nil || r.Code != 200 || snapshot.HostID != host || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(r.Body.String(), "ssh_") {
		t.Fatalf("主机授权预览不正确: %d %s", r.Code, r.Body.String())
	}
	body := map[string]any{"revision": snapshot.Revision, "add": []string{project.ID}}
	r = deliveryVariableProjectRequest(t, f, admin, http.MethodPut, path, database.GlobalDefaultProjectID(), body)
	if r.Code != 204 {
		t.Fatalf("保存主机授权失败: %d %s", r.Code, r.Body.String())
	}
	r = deliveryVariableProjectRequest(t, f, admin, http.MethodPut, path, database.GlobalDefaultProjectID(), body)
	if r.Code != 409 {
		t.Fatalf("旧主机预览未拒绝: %d", r.Code)
	}
	r = deliveryVariableProjectRequest(t, f, admin, http.MethodGet, "/projects/"+project.ID+"/infrastructure-authorization", project.ID, nil)
	var p infrastructure.Catalog
	if err := json.Unmarshal(r.Body.Bytes(), &p); err != nil || r.Code != 200 || len(p.Hosts) != 1 || p.Hosts[0].ID != host || !p.Hosts[0].Selected {
		t.Fatalf("项目详情未回显主机授权: %d %s", r.Code, r.Body.String())
	}
	var audits []model.AuditLog
	if err := f.db.Where("action = ? AND resource_type = ? AND resource_id = ? AND result = ?", access.PermissionProjectResourceAssign, "project_infrastructure_authorization", project.ID, model.AuditSucceeded).Find(&audits).Error; err != nil || len(audits) != 1 || audits[0].ProjectID != project.ID || audits[0].DepartmentID != dept.ID || !strings.Contains(string(audits[0].Metadata), host) {
		t.Fatalf("未写入项目授权审计: %v %v", len(audits), err)
	}
	r = deliveryVariableProjectRequest(t, f, admin, http.MethodPut, "/projects/"+project.ID+"/infrastructure-authorization", project.ID, map[string]any{"revision": p.Revision, "hosts": []string{}, "clusters": []any{}})
	if r.Code != 204 {
		t.Fatalf("从项目详情解除授权失败: %d", r.Code)
	}
	r = deliveryVariableProjectRequest(t, f, admin, http.MethodGet, path, database.GlobalDefaultProjectID(), nil)
	if err := json.Unmarshal(r.Body.Bytes(), &snapshot); err != nil || r.Code != 200 {
		t.Fatalf("重读主机授权失败: %v", err)
	}
	for _, item := range snapshot.Projects {
		if item.ID == project.ID && !item.Selected && !item.Inherited {
			return
		}
	}
	t.Fatal("项目详情撤权后主机菜单未同步")
}
