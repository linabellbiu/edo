package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/model"
)

func TestProjectAuthorizationHTTPContractAndAtomicAudit(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, database *gorm.DB) { deps = *value; db = database })
	defer cleanup()
	adminCookie := loginForDepartmentTest(t, router, "admin")
	admin, err := deps.Accounts.FindByUsername(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	project, err := deps.Access.CreateProject(t.Context(), admin, "项目独立授权接口", "", "")
	if err != nil {
		t.Fatal(err)
	}
	memberID := createUserForHTTPTest(t, router, adminCookie, "independent_http_reader", "", nil)
	roleID := createRoleForHTTPTest(t, router, adminCookie, "independent_http_role", []string{"application.read", "user.read"})
	if err := deps.Access.AddProjectMember(t.Context(), admin, project.ID, memberID); err != nil {
		t.Fatal(err)
	}
	memberCookie := loginForDepartmentTest(t, router, "independent_http_reader")
	path := "/api/v1/projects/" + project.ID + "/authorization"
	get := func() access.ProjectAuthorizationView {
		t.Helper()
		response := performJSONRequest(t, router, http.MethodGet, path, nil, adminCookie)
		if response.Code != http.StatusOK {
			t.Fatalf("授权预览读取失败: %d %s", response.Code, response.Body.String())
		}
		var result access.ProjectAuthorizationView
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Revision) != 64 || result.Members == nil || result.Roles == nil || result.Catalog == nil {
			t.Fatalf("预览结构不完整: %+v", result)
		}
		return result
	}
	denied := performJSONRequest(t, router, http.MethodGet, path, nil, memberCookie)
	if denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), "role_ids") {
		t.Fatalf("授权信息对无权限成员可读: %d %s", denied.Code, denied.Body.String())
	}
	preview := get()
	if preview.Mode != "inherited" {
		t.Fatal("旧项目没有保持继承模式")
	}
	for _, role := range preview.Roles {
		for _, code := range role.Permissions {
			if !access.ProjectPermission(code) {
				t.Fatal("平台权限进入项目模板")
			}
		}
	}
	input := access.ProjectAuthorizationInput{Revision: preview.Revision, Members: slices.Clone(preview.Members)}
	for i := range input.Members {
		input.Members[i].RoleIDs = []string{}
		input.Members[i].Allow = []string{}
		input.Members[i].Deny = []string{}
		if input.Members[i].UserID == memberID {
			input.Members[i].RoleIDs = []string{roleID}
		}
	}
	invalid := input
	invalid.Members = slices.Clone(input.Members)
	invalid.Members[0].Allow = []string{"user.update"}
	response := performJSONRequest(t, router, http.MethodPut, path, invalid, adminCookie)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("平台授权未返回400: %d %s", response.Code, response.Body.String())
	}
	response = performJSONRequest(t, router, http.MethodPut, path, input, memberCookie)
	if response.Code != http.StatusForbidden {
		t.Fatalf("无管理权限写授权未返回403: %d", response.Code)
	}
	response = performJSONRequest(t, router, http.MethodPut, path, input, adminCookie)
	if response.Code != http.StatusOK {
		t.Fatalf("独立授权保存失败: %d %s", response.Code, response.Body.String())
	}
	diagnosisPath := path + "/diagnosis?user_id=" + memberID + "&permission=application.read"
	blocked := performJSONRequest(t, router, http.MethodGet, diagnosisPath, nil, memberCookie)
	if blocked.Code != http.StatusForbidden || strings.Contains(blocked.Body.String(), roleID) {
		t.Fatalf("普通成员读取了诊断: %d", blocked.Code)
	}
	diagnosis := performJSONRequest(t, router, http.MethodGet, diagnosisPath, nil, adminCookie)
	var result access.PermissionDiagnosis
	if diagnosis.Code != http.StatusOK || diagnosis.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(diagnosis.Body.Bytes(), &result) != nil || !result.Allowed || result.Reason != "role" || !slices.Contains(result.RoleIDs, roleID) {
		t.Fatalf("项目管理员未收到正确的授权诊断: %d %s", diagnosis.Code, diagnosis.Body.String())
	}
	var saved access.ProjectAuthorizationView
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Mode != "independent" || saved.Revision == preview.Revision {
		t.Fatal("PUT没有返回新的独立模式预览")
	}
	if got := get(); got.Revision != saved.Revision {
		t.Fatal("返回的预览摘要与当前数据库不一致")
	}
	var count int64
	if err := db.Model(&model.AuditLog{}).Where("action = ? AND resource_id = ? AND result = ?", "project.member.update", project.ID, model.AuditSucceeded).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("成功审计缺失或重复: %d %v", count, err)
	}
	response = performJSONRequest(t, router, http.MethodPut, path, input, adminCookie)
	if response.Code != http.StatusConflict {
		t.Fatalf("旧预览未返回409: %d %s", response.Code, response.Body.String())
	}
	// 身份接口从纯项目授权显示权限，不需要全局业务角色。
	response = performJSONRequest(t, router, http.MethodGet, "/api/v1/auth/me?project_id="+project.ID, nil, memberCookie)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"application.read"`) || strings.Contains(response.Body.String(), `"user.read"`) {
		t.Fatalf("身份权限没有区分项目和平台: %d %s", response.Code, response.Body.String())
	}
	// 模拟事务内成功审计失败，不提交授权且不回显底层诊断。
	fail := errors.New("project-auth-private-storage-error")
	const callback = "test:project_authorization_audit_failure"
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_logs" {
			tx.AddError(fail)
		}
	}); err != nil {
		t.Fatal(err)
	}
	fresh := get()
	input = access.ProjectAuthorizationInput{Revision: fresh.Revision, Members: fresh.Members}
	for i := range input.Members {
		input.Members[i].RoleIDs = []string{}
	}
	response = performJSONRequest(t, router, http.MethodPut, path, input, adminCookie)
	db.Callback().Create().Remove(callback)
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), fail.Error()) {
		t.Fatalf("事务错误泄漏或错误状态码: %d %s", response.Code, response.Body.String())
	}
	if after := get(); after.Revision != fresh.Revision {
		t.Fatal("审计失败仍提交授权")
	}
}
