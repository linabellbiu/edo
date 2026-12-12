package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/applifetime"
	"edo/internal/database"
	dnsmanager "edo/internal/dns"
	"edo/internal/model"
	"edo/internal/projectresource"
)

func TestApplicationDomainHTTPPermissionsAndLifetime(t *testing.T) {
	ctx := t.Context()
	var deps Dependencies
	f := newOperationsContractFixture(t, func(d *Dependencies, db *gorm.DB) {
		d.Lifetimes = applifetime.NewService(db, d.Notifications)
		d.ProjectResources = projectresource.New(db, d.Access, d.Logger)
		deps = *d
	})
	admin, err := deps.Accounts.FindByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	member, err := deps.Accounts.CreateUser(ctx, "domain-user", "应用维护者", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	project, err := deps.Access.CreateProject(ctx, admin, "演示项目", "", member.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	role := createRoleForHTTPTest(t, f.router, f.cookie, "domain-maintainer", []string{"application.read", "application.update", "dns.read", "dns.update", "workflow.read"})
	if err := grantProjectRole(ctx, deps.Access, admin, project.ID, member.ID, role); err != nil {
		t.Fatal(err)
	}
	userCookie := loginForDepartmentTest(t, f.router, member.Username)
	stream := &streamBoundaryFixture{router: f.router.(*gin.Engine)}
	request := func(cookie *http.Cookie, method, path string, payload any, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := deliveryVariableProjectRequest(t, stream, cookie, method, path, project.ID, payload)
		if r.Code != status {
			t.Fatalf("%s %s 状态不符: got=%d want=%d body=%s", method, path, r.Code, status, r.Body.String())
		}
		assertOperationsRedacted(t, r, "mock-api-token", "mock-admin-key", "mock-webhook-secret", "mock-signing-key", "SQLSTATE", "record not found")
		return r
	}
	account := request(f.cookie, http.MethodPost, "/dns/accounts", map[string]any{"name": "演示账号", "provider": "cloudflare", "config": map[string]string{"api_token": "mock-api-token"}}, http.StatusCreated)
	domain := request(f.cookie, http.MethodPost, "/dns/domains", map[string]any{"name": "example.com", "account_id": operationsID(t, account, "account")}, http.StatusCreated)
	zoneID := operationsID(t, domain, "domain")
	policy := "/dns/domains/" + zoneID + "/registration"
	settings := map[string]any{"enabled": true, "subdomain": "*", "gateway": "apisix", "admin_url": "https://gateway.example.com", "admin_key": "mock-admin-key", "record_type": "A", "record_value": "192.0.2.10"}
	request(userCookie, http.MethodGet, policy, nil, http.StatusOK)
	request(userCookie, http.MethodPut, policy, settings, http.StatusNoContent)
	reader, err := deps.Accounts.CreateUser(ctx, "domain-reader", "应用使用者", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	readerRole := createRoleForHTTPTest(t, f.router, f.cookie, "domain-consumer", []string{"application.read", "workflow.read"})
	if err := grantProjectRole(ctx, deps.Access, admin, project.ID, reader.ID, readerRole); err != nil {
		t.Fatal(err)
	}
	readerCookie := loginForDepartmentTest(t, f.router, reader.Username)
	request(readerCookie, http.MethodGet, policy, nil, http.StatusForbidden)
	request(readerCookie, http.MethodPut, policy, settings, http.StatusForbidden)
	if operationsObject(t, request(f.cookie, http.MethodGet, policy, nil, http.StatusOK), "policy")["has_admin_key"] != true {
		t.Fatal("网关密钥未保存")
	}
	// 同部门的默认项目能读该区域，但不复用演示项目的网关或密钥。
	otherPolicy := func() map[string]any {
		t.Helper()
		r := f.request(t, http.MethodGet, "/api/v1"+policy, nil, http.StatusOK)
		assertOperationsRedacted(t, r, "mock-admin-key", "other-admin-key", "gateway.example.com")
		return operationsObject(t, r, "policy")
	}
	if p := otherPolicy(); p["enabled"] != false || p["has_admin_key"] != false || p["version"] != float64(0) {
		t.Fatalf("同部门项目串用了自动注册配置: %v", p)
	}
	f.request(t, http.MethodPut, "/api/v1"+policy, map[string]any{
		"enabled": true, "gateway": "apisix", "admin_url": "https://other.example.com", "admin_key": "other-admin-key",
		"record_type": "A", "record_value": "192.0.2.11", "subdomain": "other",
	}, http.StatusNoContent)

	scope := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: admin.ID, ProjectID: project.ID, DepartmentID: project.DepartmentID})
	repo := model.GitRepository{ID: uuid.NewString(), Name: "demo-repo", CreatedBy: admin.ID}
	if err := f.db.WithContext(scope).Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	ownerApp := model.Application{ID: uuid.NewString(), Name: "demo", RepositoryID: repo.ID, CreatedBy: admin.ID}
	if err := f.db.WithContext(scope).Create(&ownerApp).Error; err != nil {
		t.Fatal(err)
	}
	workspace := "/applications/" + ownerApp.ID + "/domain"
	lifetime := "/applications/" + ownerApp.ID + "/lifetime"
	if operationsObject(t, request(userCookie, http.MethodGet, workspace, nil, http.StatusOK), "lifetime")["term"] != applifetime.Permanent {
		t.Fatal("新应用应默认长期")
	}
	channel := request(f.cookie, http.MethodPost, "/notification-channels", map[string]string{"type": "feishu", "name": "飞书演示", "endpoint": "https://notify.example.com/mock-webhook-secret", "token": "mock-signing-key"}, http.StatusCreated)
	channelID := operationsID(t, channel, "channel")
	hidden := request(f.cookie, http.MethodPost, "/notification-channels", map[string]string{"type": "wecom", "name": "未关联渠道", "endpoint": "https://notify.example.com/hidden"}, http.StatusCreated)
	hiddenID := operationsID(t, hidden, "channel")
	if err := f.db.Create(&model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: project.ID, ResourceKind: "notification_channel", ResourceID: hiddenID, IsRemoved: true, CreatedBy: admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	request(userCookie, http.MethodPut, lifetime, applifetime.Input{Term: "1d", ChannelIDs: []string{hiddenID}}, http.StatusConflict)
	input := applifetime.Input{Term: "3d", ChannelIDs: []string{channelID}}
	request(userCookie, http.MethodPut, lifetime, input, http.StatusOK)
	var w dnsmanager.Workspace
	r := request(userCookie, http.MethodGet, workspace, nil, http.StatusOK)
	if err := json.Unmarshal(r.Body.Bytes(), &w); err != nil || w.Lifetime.Term != "3d" || w.Lifetime.Version != 1 || w.Lifetime.ExpiresAt == nil || len(w.Channels) != 1 || w.Channels[0].ID != channelID || len(w.Domains) != 1 || w.Domains[0].ID != zoneID {
		t.Fatalf("未读回期限和可用资源: %s %v", r.Body.String(), err)
	}
	r = request(userCookie, http.MethodPut, lifetime, input, http.StatusConflict)
	var body errorResponse
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || body.Message != applifetime.ErrVersion.Error() {
		t.Fatalf("错误提示不符: %s %v", r.Body.String(), err)
	}
	request(userCookie, http.MethodPost, workspace, map[string]string{"domain_id": zoneID, "label": "demo"}, http.StatusNotFound)
	wf := model.ReleaseWorkflow{ID: uuid.NewString(), ApplicationID: ownerApp.ID, Name: "测试", CreatedBy: admin.ID}
	if err := f.db.WithContext(scope).Create(&wf).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	bindings := []model.ApplicationDomain{
		{ID: uuid.NewString(), ApplicationID: ownerApp.ID, DomainID: zoneID, Name: "demo.example.com", Status: "pending", ProjectID: project.ID, DepartmentID: project.DepartmentID, NextAttempt: now},
		{ID: uuid.NewString(), ApplicationID: ownerApp.ID, DomainID: zoneID, Name: "test.example.com", Status: "active", ProjectID: project.ID, DepartmentID: project.DepartmentID, WorkflowID: wf.ID, NodeID: "register", DeploymentID: uuid.NewString(), PipelineRunID: uuid.NewString(), NextAttempt: now},
	}
	if err := f.db.WithContext(scope).Create(&bindings).Error; err != nil {
		t.Fatal(err)
	}
	wfPath := "/applications/" + ownerApp.ID + "/workflows/" + wf.ID + "/domains"
	var taskView dnsmanager.WorkflowDomains
	r = request(readerCookie, http.MethodGet, wfPath, nil, http.StatusOK)
	assertOperationsRedacted(t, r, "gateway.example.com")
	if err := json.Unmarshal(r.Body.Bytes(), &taskView); err != nil || len(taskView.Domains) != 1 || len(taskView.Bindings) != 1 || taskView.Bindings[0].ID != bindings[1].ID || taskView.Bindings[0].WorkflowID != wf.ID {
		t.Fatalf("流水线可用区域或绑定不符: %s %v", r.Body.String(), err)
	}
	request(readerCookie, http.MethodGet, "/applications/"+ownerApp.ID+"/workflows/"+uuid.NewString()+"/domains", nil, http.StatusNotFound)
	request(readerCookie, http.MethodDelete, workspace, map[string]string{"id": bindings[1].ID}, http.StatusForbidden)
	request(f.cookie, http.MethodPut, policy, map[string]any{"enabled": false, "version": 1}, http.StatusNoContent)
	if p := otherPolicy(); p["enabled"] != true || p["subdomain"] != "other" || p["version"] != float64(1) {
		t.Fatalf("另一个项目的注册开关被改写: %v", p)
	}
	r = request(userCookie, http.MethodGet, workspace, nil, http.StatusOK)
	assertOperationsRedacted(t, r, "gateway.example.com")
	var paused dnsmanager.Workspace
	if err := json.Unmarshal(r.Body.Bytes(), &paused); err != nil || len(paused.Domains) != 0 || len(paused.Bindings) != 2 || paused.Bindings[0].Name != "demo.example.com" || paused.Bindings[0].Status != "pending" {
		t.Fatalf("暂停自动注册未保留已申请的域名: %s %v", r.Body.String(), err)
	}
	request(userCookie, http.MethodDelete, workspace, map[string]string{"id": paused.Bindings[0].ID}, http.StatusAccepted)
	r = request(userCookie, http.MethodGet, workspace, nil, http.StatusOK)
	if err := json.Unmarshal(r.Body.Bytes(), &paused); err != nil || len(paused.Bindings) != 2 || paused.Bindings[0].Status != "releasing" || paused.Bindings[1].Status != "active" {
		t.Fatal("关闭自动注册后仍应允许释放已有域名")
	}

	ownerRepo := createRepositoryForDepartmentTest(t, f.router, f.cookie, "other-owner-repo")
	shared := createApplicationForDepartmentTest(t, f.router, f.cookie, "other_owner", ownerRepo)
	if err := f.db.Create(&model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: shared, TargetProjectID: project.ID, CreatedBy: admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	base := "/applications/" + shared
	request(userCookie, http.MethodGet, base+"/domain", nil, http.StatusForbidden)
	request(userCookie, http.MethodPut, base+"/lifetime", input, http.StatusForbidden)
	request(userCookie, http.MethodGet, base+"/workflows/"+wf.ID+"/domains", nil, http.StatusForbidden)
	request(userCookie, http.MethodDelete, base+"/domain", map[string]string{"id": uuid.NewString()}, http.StatusForbidden)
	request(f.cookie, http.MethodPut, base+"/lifetime", input, http.StatusConflict)
	ownerChannel := f.createChannel(t, "owner-channel")
	input.ChannelIDs = []string{ownerChannel}
	request(f.cookie, http.MethodPut, base+"/lifetime", input, http.StatusOK)
	var saved model.ApplicationLifetime
	if err := f.db.First(&saved, "application_id = ?", shared).Error; err != nil || saved.ProjectID != database.GlobalDefaultProjectID() || saved.UpdatedBy != admin.ID {
		t.Fatalf("超管未写入应用原件: %+v %v", saved, err)
	}
	assertOperationsNoJobs(t, f.db)

	// 业务异常只允许返回预定提示，未知异常统一给出内部错误。
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{errors.Join(dnsmanager.ErrUnavailable, errors.New("SQLSTATE 123")), http.StatusConflict, "application_domain_conflict"},
		{errors.New("SQLSTATE 456"), http.StatusInternalServerError, "internal_error"},
	} {
		res := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(res)
		c.Request = httptest.NewRequest(http.MethodGet, workspace, nil)
		applicationDomainHandler{logger: deps.Logger}.fail(c, tc.err)
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || res.Code != tc.status || body.Code != tc.code || body.Message == "" {
			t.Fatalf("外部错误格式不正确: %s %v", res.Body.String(), err)
		}
		assertOperationsRedacted(t, res, "SQLSTATE")
	}
}
