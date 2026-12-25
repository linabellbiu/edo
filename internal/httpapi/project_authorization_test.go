package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"gorm.io/gorm"

	"edo/internal/model"
)

func TestProjectDetailOnlyManagesResourceMembership(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, database *gorm.DB) { deps = *value; db = database })
	defer cleanup()
	adminCookie := loginForDepartmentTest(t, router, "admin")
	admin, err := deps.Accounts.FindByUsername(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	project, err := deps.Access.CreateProject(t.Context(), admin, "资源范围接口", "", "")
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

	for _, cookie := range []*http.Cookie{adminCookie, memberCookie} {
		for _, req := range []struct{ method, url string }{
			{http.MethodGet, path}, {http.MethodPut, path}, {http.MethodGet, path + "/diagnosis?user_id=" + memberID + "&permission=application.read"},
		} {
			response := performJSONRequest(t, router, req.method, req.url, map[string]any{"members": []any{map[string]any{"user_id": memberID, "role_ids": []string{roleID}}}}, cookie)
			if response.Code != http.StatusNotFound {
				t.Fatalf("仍开放项目角色接口 %s %s %d", req.method, req.url, response.Code)
			}
		}
	}
	response := performJSONRequest(t, router, http.MethodGet, "/api/v1/projects/"+project.ID, nil, adminCookie)
	var detail map[string]json.RawMessage
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &detail) != nil {
		t.Fatalf("读取项目详情失败 %d", response.Code)
	}
	for _, key := range []string{"permissions", "roles", "catalog", "authorization"} {
		if _, ok := detail[key]; ok {
			t.Fatalf("项目详情仍返回 %s", key)
		}
	}
	var members []map[string]json.RawMessage
	if err := json.Unmarshal(detail["members"], &members); err != nil || len(members) == 0 {
		t.Fatal("缺少项目成员", err)
	}
	for _, member := range members {
		if member["role_ids"] != nil || member["permissions"] != nil {
			t.Fatal("成员夹带角色权限")
		}
	}
	for _, entry := range []any{&model.ProjectAuthorization{}, &model.ProjectMemberRole{}, &model.ProjectMemberPermission{}} {
		var count int64
		if err := db.Model(entry).Where("project_id = ?", project.ID).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("仍产生项目授权记录 %T %d %v", entry, count, err)
		}
	}
	var count int64
	if err := db.Model(&model.UserRole{}).Where("user_id = ?", memberID).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("加入项目意外新增账号角色", count, err)
	}
}
