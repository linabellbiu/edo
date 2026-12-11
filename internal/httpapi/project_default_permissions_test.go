package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"edo/internal/database"
)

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
