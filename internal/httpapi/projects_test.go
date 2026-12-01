package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"edo/internal/access"
	"edo/internal/database"
)

func TestProjectHTTPMembershipIsolationAndRevocation(t *testing.T) {
	router, cleanup := newAuthTestRouter(t)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	createProject := func(name string) string {
		t.Helper()
		r := performJSONRequest(t, router, http.MethodPost, "/api/v1/projects", map[string]any{"name": name}, admin)
		if r.Code != 201 {
			t.Fatal(r.Code, r.Body.String())
		}
		var v struct{ Project struct{ ID string } }
		if err := json.Unmarshal(r.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v.Project.ID
	}
	a, b := createProject("项目一"), createProject("项目二")
	userID := createUserForHTTPTest(t, router, admin, "space-reader", database.DefaultDepartmentID, nil)
	readerRole := createRoleForHTTPTest(t, router, admin, "space-reader-role", []string{"project.read", "repository.read", "application.read"})
	assign := func(project, role string) {
		t.Helper()
		bindRoleAndProjectForHTTPTest(t, router, admin, userID, role, project)
	}
	// 角色是全局权限集合：同一只读角色在两个项目使用，权限随项目访问范围生效。
	assign(a, readerRole)
	assign(b, readerRole)
	member := loginForDepartmentTest(t, router, "space-reader")
	repo := func(project string) string {
		t.Helper()
		r := performJSONRequest(t, router, http.MethodPost, "/api/v1/repositories?project_id="+project, map[string]any{"name": "同名仓库", "provider": "generic", "clone_url": "https://example.com/team/project.git", "default_branch": "main", "auth_type": "none"}, admin)
		if r.Code != 201 {
			t.Fatal(r.Code, r.Body.String())
		}
		var v struct{ Repository struct{ ID string } }
		json.Unmarshal(r.Body.Bytes(), &v)
		return v.Repository.ID
	}
	repoA, repoB := repo(a), repo(b)
	assertListContainsOnlyDepartmentResource(t, router, member, "/api/v1/repositories?project_id="+a, "repositories", repoA, repoB)
	assertListContainsOnlyDepartmentResource(t, router, admin, "/api/v1/repositories?project_id="+b, "repositories", repoB, repoA)
	denied := performJSONRequest(t, router, http.MethodPost, "/api/v1/repositories?project_id="+a, map[string]string{"name": "禁止创建"}, member)
	if denied.Code != 403 {
		t.Fatal("只读角色出现创建入口", denied.Code, denied.Body.String())
	}
	// 只读角色没有删除动作，同一请求在动作授权阶段就被拒绝。
	foreign := performJSONRequest(t, router, http.MethodDelete, "/api/v1/repositories/"+repoA+"?project_id="+b, nil, member)
	if foreign.Code != http.StatusForbidden {
		t.Fatal("只读角色出现删除入口", foreign.Code, foreign.Body.String())
	}
	// 具备删除动作的成员用错误项目头访问他项目资源时按不存在处理。
	deleteRole := createRoleForHTTPTest(t, router, admin, "space-deleter", []string{access.PermissionRepositoryDelete})
	assign(b, deleteRole)
	foreign = performJSONRequest(t, router, http.MethodDelete, "/api/v1/repositories/"+repoA+"?project_id="+b, nil, member)
	if foreign.Code != http.StatusNotFound {
		t.Fatal("跨项目ID应按不存在处理", foreign.Code, foreign.Body.String())
	}
	// 项目内权限不能通过项目头扩大为平台用户管理权限。
	platform := performJSONRequest(t, router, http.MethodGet, "/api/v1/users?project_id="+b, nil, member)
	if platform.Code != 403 {
		t.Fatal("项目角色越权访问平台用户", platform.Code)
	}
	removed := performJSONRequest(t, router, http.MethodDelete, "/api/v1/projects/"+a+"/members/"+userID, nil, admin)
	if removed.Code != http.StatusNoContent {
		t.Fatal("移除项目访问失败", removed.Code, removed.Body.String())
	}
	// 角色仍在但已不在该项目：项目动作立即失效。
	denied = performJSONRequest(t, router, http.MethodGet, "/api/v1/repositories?project_id="+a, nil, member)
	if denied.Code != 403 {
		t.Fatal("移除后旧会话仍可访问项目", denied.Code)
	}
	// 伪造 Header 不能改变成员资格。
	request := httptest.NewRequest(http.MethodGet, "/api/v1/repositories", nil)
	request.AddCookie(member)
	request.Header.Set("X-EDO-Project-ID", a)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 403 {
		t.Fatal("伪造项目头绕过授权")
	}
	projects := performJSONRequest(t, router, http.MethodGet, "/api/v1/projects", nil, member)
	if bytes.Contains(projects.Body.Bytes(), []byte(a)) || !bytes.Contains(projects.Body.Bytes(), []byte(b)) {
		t.Fatal("项目列表未及时撤权", projects.Body.String())
	}
	deleteBusy := performJSONRequest(t, router, http.MethodDelete, "/api/v1/projects/"+b, nil, admin)
	if deleteBusy.Code != 409 {
		t.Fatal("有资源项目不能删除", deleteBusy.Code, deleteBusy.Body.String())
	}
}

func TestProjectHTTPMemberManagementKeepsLastManager(t *testing.T) {
	router, cleanup := newAuthTestRouter(t)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	creator := createRoleForHTTPTest(t, router, admin, "owner-create", []string{"project.create"})
	memberManager := createRoleForHTTPTest(t, router, admin, "owner-limited", []string{"project.read", "project.member.update"})
	firstID := createUserForHTTPTest(t, router, admin, "owner-first", database.DefaultDepartmentID, []string{creator})
	secondID := createUserForHTTPTest(t, router, admin, "owner-second", database.DefaultDepartmentID, nil)
	managerID := createUserForHTTPTest(t, router, admin, "owner-manager", database.DefaultDepartmentID, []string{memberManager})
	first := loginForDepartmentTest(t, router, "owner-first")
	created := performJSONRequest(t, router, http.MethodPost, "/api/v1/projects", map[string]string{"name": "管理员移交回归"}, first)
	var item struct{ Project struct{ ID string } }
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &item) != nil || item.Project.ID == "" {
		t.Fatalf("普通用户创建项目失败: status=%d body=%s", created.Code, created.Body.String())
	}
	// 系统不再自动给创建人分配角色：由管理员显式分配成员管理角色。
	bindRoleAndProjectForHTTPTest(t, router, admin, firstID, memberManager, item.Project.ID)
	memberPath := func(userID string) string { return "/api/v1/projects/" + item.Project.ID + "/members/" + userID }
	add := func(actor *http.Cookie, userID string, expected int) {
		t.Helper()
		if response := performJSONRequest(t, router, http.MethodPut, memberPath(userID), nil, actor); response.Code != expected {
			t.Fatalf("添加项目成员结果不符: status=%d want=%d body=%s", response.Code, expected, response.Body.String())
		}
	}
	remove := func(actor *http.Cookie, userID string, expected int) {
		t.Helper()
		if response := performJSONRequest(t, router, http.MethodDelete, memberPath(userID), nil, actor); response.Code != expected {
			t.Fatalf("移除项目成员结果不符: status=%d want=%d body=%s", response.Code, expected, response.Body.String())
		}
	}
	second := loginForDepartmentTest(t, router, "owner-second")
	manager := loginForDepartmentTest(t, router, "owner-manager")
	add(first, secondID, http.StatusNoContent)
	add(first, managerID, http.StatusNoContent)
	// 项目创建者不能移除自己，避免项目失去管理入口。
	remove(first, firstID, http.StatusForbidden)
	// 只有项目访问、没有成员管理权限的成员不能移除其他人。
	remove(second, firstID, http.StatusForbidden)
	// 成员管理权限来自角色，与项目访问范围一起决定能否移除成员。
	remove(manager, secondID, http.StatusNoContent)
	detail := performJSONRequest(t, router, http.MethodGet, "/api/v1/projects/"+item.Project.ID, nil, first)
	var members struct {
		Members []struct {
			UserID string `json:"user_id"`
		} `json:"members"`
	}
	if detail.Code != http.StatusOK || json.Unmarshal(detail.Body.Bytes(), &members) != nil {
		t.Fatalf("不能读回被拒绝操作后的成员: status=%d body=%s", detail.Code, detail.Body.String())
	}
	remaining := map[string]bool{}
	for _, member := range members.Members {
		remaining[member.UserID] = true
	}
	if len(remaining) != 2 || !remaining[firstID] || !remaining[managerID] || remaining[secondID] {
		t.Fatalf("拒绝请求改变了成员: %+v", remaining)
	}
	remove(first, managerID, http.StatusNoContent)
}
