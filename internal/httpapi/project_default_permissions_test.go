package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

func TestSetGlobalDefaultProjectHTTPPermissionsAndInvalidation(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(d *Dependencies, conn *gorm.DB) { deps, db = *d, conn })
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	initial := database.GlobalDefaultProjectID()
	department := createDepartmentForHTTPTest(t, router, admin, "默认项目目标部门")
	target := createOrdinaryProjectForHTTPTest(t, router, admin, "候选默认项目", department)
	role := createRoleForHTTPTest(t, router, admin, "default-project-editor", []string{"project.update", "project.member.update", "repository.read"})
	memberID := createUserForHTTPTest(t, router, admin, "default-project-editor", "", []string{role})
	member := loginForDepartmentTest(t, router, "default-project-editor")
	setterRole := createRoleForHTTPTest(t, router, admin, "default-project-setter", []string{access.PermissionProjectDefaultSet})
	setterID := createUserForHTTPTest(t, router, admin, "default-project-setter", "", []string{setterRole})
	setter := loginForDepartmentTest(t, router, "default-project-setter")
	identity := performJSONRequest(t, router, http.MethodGet, "/api/v1/auth/me", nil, setter)
	if identity.Code != http.StatusOK || !bytes.Contains(identity.Body.Bytes(), []byte(access.PermissionProjectDefaultSet)) {
		t.Fatalf("当前身份缺少设置全局默认项目权限 %d %s", identity.Code, identity.Body.String())
	}

	setDefault := func(cookie *http.Cookie, id, expectedID string, want int) {
		t.Helper()
		result := performJSONRequest(t, router, http.MethodPut, "/api/v1/projects/"+id+"/default", map[string]string{"expected_default_id": expectedID}, cookie)
		if result.Code != want {
			t.Fatalf("设置全局默认项目返回 %d，期望 %d，正文 %s", result.Code, want, result.Body.String())
		}
		if want == http.StatusOK {
			var body struct{ Project model.Project }
			if err := json.Unmarshal(result.Body.Bytes(), &body); err != nil || body.Project.ID != id || !body.Project.IsDefault || !body.Project.IsActive {
				t.Fatalf("未返回真实的全局默认项目 %s", result.Body.String())
			}
		}
	}
	assertCatalog := func(cookie *http.Cookie, path string, wantTarget bool) {
		t.Helper()
		result := performJSONRequest(t, router, http.MethodGet, path, nil, cookie)
		if result.Code != http.StatusOK || bytes.Contains(result.Body.Bytes(), []byte(target)) != wantTarget {
			t.Fatalf("项目目录越权或缺少候选 %s %d %s", path, result.Code, result.Body.String())
		}
	}
	assertCatalog(member, "/api/v1/projects?scope=manage", false)
	managed := performJSONRequest(t, router, http.MethodGet, "/api/v1/projects?scope=manage", nil, setter)
	var candidates struct {
		Projects []struct {
			ID         string `json:"id"`
			CanEnter   *bool  `json:"can_enter"`
			CanInspect *bool  `json:"can_inspect"`
			IsDefault  bool   `json:"is_default"`
		}
	}
	if managed.Code != http.StatusOK || json.Unmarshal(managed.Body.Bytes(), &candidates) != nil || len(candidates.Projects) != 2 {
		t.Fatalf("设置全局默认项目的候选目录不完整 %d %s", managed.Code, managed.Body.String())
	}
	for _, item := range candidates.Projects {
		wantAccess := item.ID == initial
		if item.ID != initial && item.ID != target || item.IsDefault != wantAccess || item.CanEnter == nil || *item.CanEnter != wantAccess || item.CanInspect == nil || *item.CanInspect != wantAccess {
			t.Fatalf("可设置默认项目的用户不应自动获得目标访问权限 %s", managed.Body.String())
		}
	}
	assertCatalog(setter, "/api/v1/projects", false)
	detail := performJSONRequest(t, router, http.MethodGet, "/api/v1/projects/"+target, nil, setter)
	if detail.Code != http.StatusNotFound {
		t.Fatalf("设置全局默认项目权限不应授予未加入项目的成员详情 %d %s", detail.Code, detail.Body.String())
	}
	setDefault(member, target, initial, http.StatusForbidden)
	setDefault(setter, target, "", http.StatusBadRequest)
	setDefault(setter, target, "invalid", http.StatusBadRequest)
	inactive := createOrdinaryProjectForHTTPTest(t, router, admin, "已停用的候选项目", "")
	disabled := performJSONRequest(t, router, http.MethodPut, "/api/v1/projects/"+inactive, map[string]any{"name": "已停用的候选项目", "is_active": false}, admin)
	if disabled.Code != http.StatusNoContent {
		t.Fatal(disabled.Code, disabled.Body.String())
	}
	setDefault(setter, inactive, initial, http.StatusBadRequest)
	sub, err := deps.Sessions.Invalidations().Subscribe(t.Context(), memberID, member.Value)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	setDefault(setter, target, initial, http.StatusOK)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if msg, err := sub.ReceiveMessage(ctx); err != nil || !strings.HasSuffix(msg.Channel, ":policy:all") || msg.Payload != "stale" {
		t.Fatalf("未广播默认项目变化 %v", err)
	}
	// 同一登录会话应立即切换兜底范围，旧表单也不能覆盖其他人的修改。
	setDefault(admin, initial, initial, http.StatusConflict)
	assertCatalog(member, "/api/v1/projects", true)
	for projectID, want := range map[string]int{initial: http.StatusForbidden, target: http.StatusOK} {
		result := performJSONRequest(t, router, http.MethodGet, "/api/v1/repositories?project_id="+projectID, nil, member)
		if result.Code != want {
			t.Fatalf("兜底项目范围未生效 %s %d %s", projectID, result.Code, result.Body.String())
		}
	}
	denied := performJSONRequest(t, router, http.MethodPut, "/api/v1/users/"+setterID+"/permissions", map[string][]string{
		"allow": {}, "deny": {access.PermissionProjectDefaultSet},
	}, admin)
	if denied.Code != http.StatusNoContent {
		t.Fatal(denied.Code, denied.Body.String())
	}
	assertCatalog(setter, "/api/v1/projects?scope=manage", true)
	setDefault(setter, initial, target, http.StatusForbidden)
	setDefault(admin, initial, target, http.StatusOK)
	assertCatalog(setter, "/api/v1/projects?scope=manage", false)
	assertCatalog(member, "/api/v1/projects", false)
	for _, check := range []struct {
		actor  string
		id     string
		result model.AuditResult
	}{
		{memberID, target, model.AuditDenied},
		{setterID, target, model.AuditSucceeded},
		{setterID, initial, model.AuditDenied},
	} {
		var count int64
		if err := db.Model(&model.AuditLog{}).Where("action = ? AND resource_type = ? AND resource_id = ? AND actor_user_id = ? AND result = ?", access.PermissionProjectDefaultSet, "project", check.id, check.actor, check.result).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("全局默认项目审计缺失或重复 %+v %d %v", check, count, err)
		}
	}
}

func TestSetGlobalDefaultProjectHTTPAtomicAudit(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, conn *gorm.DB) { db = conn })
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	initial := database.GlobalDefaultProjectID()
	target := createOrdinaryProjectForHTTPTest(t, router, admin, "默认项目审计回滚", "")
	const callback = "test:project_default_set_audit_failure"
	fail := errors.New("project-default-private-storage-error")
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_logs" {
			tx.AddError(fail)
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Create().Remove(callback)
	result := performJSONRequest(t, router, http.MethodPut, "/api/v1/projects/"+target+"/default", map[string]string{"expected_default_id": initial}, admin)
	if result.Code != http.StatusInternalServerError || strings.Contains(result.Body.String(), fail.Error()) {
		t.Fatalf("审计失败未返回安全错误 %d %s", result.Code, result.Body.String())
	}
	var defaults []string
	if err := db.Model(&model.Project{}).Where("is_default = ?", true).Pluck("uuid", &defaults).Error; err != nil || len(defaults) != 1 || defaults[0] != initial {
		t.Fatalf("审计失败没有回滚默认项目 %v %v", defaults, err)
	}
}

func TestGlobalDefaultProjectHTTPFallbackScopeAndManagement(t *testing.T) {
	router, cleanup := newAuthTestRouter(t)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	department := createDepartmentForHTTPTest(t, router, admin, "合成兜底异部门")
	role := createRoleForHTTPTest(t, router, admin, "fallback-http-role", []string{"project.read", "project.update", "project.member.update", "repository.read", "repository.create"})
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/users", map[string]any{"username": "fallback-http-member", "nickname": "合成兜底成员", "password": "correct horse battery staple", "department_id": department, "role_ids": []string{role}}, admin)
	if response.Code != http.StatusCreated {
		t.Fatal(response.Code, response.Body.String())
	}
	var user struct{ User struct{ ID string } }
	if err := json.Unmarshal(response.Body.Bytes(), &user); err != nil {
		t.Fatal(err)
	}
	member := loginForDepartmentTest(t, router, "fallback-http-member")
	project := database.GlobalDefaultProjectID()
	projects := performJSONRequest(t, router, http.MethodGet, "/api/v1/projects", nil, member)
	if projects.Code != http.StatusOK || !bytes.Contains(projects.Body.Bytes(), []byte(project)) {
		t.Fatalf("缺少动态默认: %d %s", projects.Code, projects.Body.String())
	}
	created := performJSONRequest(t, router, http.MethodPost, "/api/v1/repositories?project_id="+project, map[string]any{"name": "合成兜底仓库", "provider": "generic", "clone_url": "https://example.com/fallback.git", "default_branch": "main", "auth_type": "none"}, member)
	if created.Code != http.StatusCreated {
		t.Fatalf("异部门默认范围不能创建资源: %d %s", created.Code, created.Body.String())
	}
	var resource struct{ Repository struct{ ID string } }
	if err := json.Unmarshal(created.Body.Bytes(), &resource); err != nil {
		t.Fatal(err)
	}
	foreign := performJSONRequest(t, router, http.MethodPost, "/api/v1/repositories?project_id="+project, map[string]any{"name": "合成其他部门仓库", "provider": "generic", "clone_url": "https://example.com/foreign.git", "default_branch": "main", "auth_type": "none"}, admin)
	var foreignResource struct{ Repository struct{ ID string } }
	if foreign.Code != http.StatusCreated || json.Unmarshal(foreign.Body.Bytes(), &foreignResource) != nil {
		t.Fatal(foreign.Code, foreign.Body.String())
	}
	assertListContainsOnlyDepartmentResource(t, router, member, "/api/v1/repositories?project_id="+project, "repositories", resource.Repository.ID, foreignResource.Repository.ID)
	createUserForHTTPTest(t, router, admin, "fallback-http-other-member", database.DefaultDepartmentID, []string{role})
	otherMember := loginForDepartmentTest(t, router, "fallback-http-other-member")
	assertListContainsOnlyDepartmentResource(t, router, otherMember, "/api/v1/repositories?project_id="+project, "repositories", foreignResource.Repository.ID, resource.Repository.ID)
	all := performJSONRequest(t, router, http.MethodGet, "/api/v1/repositories?project_id="+project, nil, admin)
	if all.Code != http.StatusOK || !bytes.Contains(all.Body.Bytes(), []byte(resource.Repository.ID)) || !bytes.Contains(all.Body.Bytes(), []byte(foreignResource.Repository.ID)) {
		t.Fatalf("超管未能读取全局默认的所有部门资源: %d %s", all.Code, all.Body.String())
	}
	// 普通兜底成员可以查看自己的权限，但不能取得其他部门的成员目录或管理全局默认。
	detail := performJSONRequest(t, router, http.MethodGet, "/api/v1/projects/"+project, nil, member)
	var view struct {
		Members     []any
		Users       []any
		Permissions []string
	}
	if detail.Code != http.StatusOK || json.Unmarshal(detail.Body.Bytes(), &view) != nil || len(view.Members) != 0 || len(view.Users) != 0 || len(view.Permissions) == 0 {
		t.Fatalf("默认权限读取或成员隐私异常: %d %s", detail.Code, detail.Body.String())
	}
	for _, path := range []string{"/api/v1/projects/" + project + "/authorization"} {
		denied := performJSONRequest(t, router, http.MethodGet, path, nil, member)
		if denied.Code != http.StatusForbidden {
			t.Fatalf("普通成员可管理默认授权: %d %s", denied.Code, denied.Body.String())
		}
	}
	denied := performJSONRequest(t, router, http.MethodPut, "/api/v1/projects/"+project, map[string]any{"name": "不允许修改", "is_active": true}, member)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("普通成员修改默认: %d %s", denied.Code, denied.Body.String())
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		invalid := performJSONRequest(t, router, method, "/api/v1/projects/"+project+"/members/"+user.User.ID, nil, admin)
		if invalid.Code != http.StatusBadRequest {
			t.Fatalf("默认手动成员未拒绝: %d %s", invalid.Code, invalid.Body.String())
		}
	}
	ordinary := performJSONRequest(t, router, http.MethodPost, "/api/v1/projects", map[string]string{"name": "合成普通HTTP项目"}, admin)
	var p struct{ Project struct{ ID string } }
	if ordinary.Code != http.StatusCreated || json.Unmarshal(ordinary.Body.Bytes(), &p) != nil {
		t.Fatal(ordinary.Code, ordinary.Body.String())
	}
	assigned := performJSONRequest(t, router, http.MethodPut, "/api/v1/projects/"+p.Project.ID+"/members/"+user.User.ID, nil, admin)
	if assigned.Code != http.StatusNoContent {
		t.Fatal(assigned.Code, assigned.Body.String())
	}
	denied = performJSONRequest(t, router, http.MethodGet, "/api/v1/repositories?project_id="+project, nil, member)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("加入普通项目后旧默认会话仍可访问: %d %s", denied.Code, denied.Body.String())
	}
	inactive := performJSONRequest(t, router, http.MethodPut, "/api/v1/projects/"+p.Project.ID, map[string]any{"name": "合成普通HTTP项目", "is_active": false}, admin)
	if inactive.Code != http.StatusNoContent {
		t.Fatalf("停用普通项目失败: %d %s", inactive.Code, inactive.Body.String())
	}
	denied = performJSONRequest(t, router, http.MethodGet, "/api/v1/repositories?project_id="+project, nil, member)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("停用项目成员被错误恢复默认资格: %d %s", denied.Code, denied.Body.String())
	}
	restoredProject := performJSONRequest(t, router, http.MethodPut, "/api/v1/projects/"+p.Project.ID, map[string]any{"name": "合成普通HTTP项目", "is_active": true}, admin)
	if restoredProject.Code != http.StatusNoContent {
		t.Fatalf("恢复普通项目失败: %d %s", restoredProject.Code, restoredProject.Body.String())
	}
	removed := performJSONRequest(t, router, http.MethodDelete, "/api/v1/projects/"+p.Project.ID+"/members/"+user.User.ID, nil, admin)
	if removed.Code != http.StatusNoContent {
		t.Fatalf("移除普通成员失败: %d %s", removed.Code, removed.Body.String())
	}
	assertListContainsOnlyDepartmentResource(t, router, member, "/api/v1/repositories?project_id="+project, "repositories", resource.Repository.ID, foreignResource.Repository.ID)
}
