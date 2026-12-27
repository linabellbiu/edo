package httpapi

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/model"
)

func TestDepartmentAccessHTTP(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, value *gorm.DB) { db = value })
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	id := createDepartmentForHTTPTest(t, router, admin, "授权部门")
	path := "/api/v1/departments/" + id + "/access"
	request := func(method string, body any, cookie *http.Cookie, status int) access.DepartmentAccess {
		t.Helper()
		response := performJSONRequest(t, router, method, path, body, cookie)
		if response.Code != status {
			t.Fatalf("部门授权 HTTP %s 返回 %d，期望 %d，响应 %s", method, response.Code, status, response.Body)
		}
		var result access.DepartmentAccess
		if status == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Revision == "" {
				t.Fatalf("无效的部门授权快照: %v %s", err, response.Body)
			}
		}
		return result
	}
	empty := request(http.MethodGet, nil, admin, http.StatusOK)
	if empty.RoleIDs == nil || empty.PermissionOverrides.Allow == nil || empty.PermissionOverrides.Deny == nil {
		t.Fatal("未设置的部门授权必须以空列表返回")
	}
	one := createRoleForHTTPTest(t, router, admin, "team-admin", []string{access.PermissionDepartmentUpdate})
	two := createRoleForHTTPTest(t, router, admin, "team-reader", []string{access.PermissionUserRead, access.PermissionAuditRead})
	input := access.DepartmentAccess{
		RoleIDs: []string{two, one, two}, Revision: empty.Revision,
		PermissionOverrides: access.UserPermissionOverrides{Allow: []string{access.PermissionRoleRead}, Deny: []string{access.PermissionAuditRead}},
	}
	saved := request(http.MethodPut, input, admin, http.StatusOK)
	if saved.Revision == empty.Revision || len(saved.RoleIDs) != 2 || !slices.Contains(saved.RoleIDs, one) || !slices.Contains(saved.RoleIDs, two) ||
		!reflect.DeepEqual(saved.PermissionOverrides, input.PermissionOverrides) {
		t.Fatalf("多角色或额外规则保存异常: %+v", saved)
	}
	request(http.MethodPut, empty, admin, http.StatusConflict)
	request(http.MethodPut, map[string]any{"revision": saved.Revision, "role_ids": []string{}}, admin, http.StatusBadRequest)
	invalid := saved
	invalid.PermissionOverrides.Allow = []string{"*"}
	request(http.MethodPut, invalid, admin, http.StatusBadRequest)
	invalid = saved
	invalid.RoleIDs = []string{"missing"}
	request(http.MethodPut, invalid, admin, http.StatusBadRequest)
	if got := request(http.MethodGet, nil, admin, http.StatusOK); !reflect.DeepEqual(got, saved) {
		t.Fatalf("无效提交覆盖了部门授权: %+v", got)
	}
	memberID := createUserForHTTPTest(t, router, admin, "new-member", id, nil)
	member := loginForDepartmentTest(t, router, "new-member")
	request(http.MethodGet, nil, member, http.StatusForbidden)
	request(http.MethodPut, saved, member, http.StatusForbidden)
	check := func(path string, status int) {
		t.Helper()
		if response := performJSONRequest(t, router, http.MethodGet, path, nil, member); response.Code != status {
			t.Fatalf("成员访问 %s 返回 %d，期望 %d", path, response.Code, status)
		}
	}
	check("/api/v1/users", http.StatusOK)
	check("/api/v1/roles", http.StatusOK)
	check("/api/v1/audit-logs", http.StatusForbidden)
	for _, table := range []string{"user_roles", "user_permissions"} {
		var count int64
		if err := db.Table(table).Where("user_id = ?", memberID).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("部门授权不应写入个人表 %s: %d %v", table, count, err)
		}
	}
	extra := createRoleForHTTPTest(t, router, admin, "member-extra", []string{access.PermissionDepartmentRead})
	personal := performJSONRequest(t, router, http.MethodPut, "/api/v1/users/"+memberID+"/access", map[string]any{
		"role_ids": []string{extra}, "allow": []string{access.PermissionAuditRead}, "deny": []string{access.PermissionRoleRead},
	}, admin)
	if personal.Code != http.StatusNoContent {
		t.Fatalf("未能给已有部门角色的成员单独授权: %d %s", personal.Code, personal.Body)
	}
	users := performJSONRequest(t, router, http.MethodGet, "/api/v1/users", nil, admin)
	var directory struct {
		Users []struct {
			ID                 string                         `json:"id"`
			RoleIDs            []string                       `json:"role_ids"`
			InheritedRoleIDs   []string                       `json:"inherited_role_ids"`
			RoleNames          map[string]string              `json:"role_names"`
			Overrides          access.UserPermissionOverrides `json:"permission_overrides"`
			InheritedOverrides access.UserPermissionOverrides `json:"inherited_permission_overrides"`
		} `json:"users"`
	}
	if users.Code != http.StatusOK || json.Unmarshal(users.Body.Bytes(), &directory) != nil {
		t.Fatalf("读取成员授权来源失败: %d %s", users.Code, users.Body)
	}
	found := false
	for _, user := range directory.Users {
		if user.ID != memberID {
			continue
		}
		found = true
		if !slices.Equal(user.RoleIDs, []string{extra}) || !slices.Equal(user.InheritedRoleIDs, saved.RoleIDs) ||
			user.RoleNames[one] != "team-admin" || user.RoleNames[two] != "team-reader" || user.RoleNames[extra] != "member-extra" ||
			!reflect.DeepEqual(user.InheritedOverrides, saved.PermissionOverrides) || !slices.Equal(user.Overrides.Allow, []string{access.PermissionAuditRead}) ||
			!slices.Equal(user.Overrides.Deny, []string{access.PermissionRoleRead}) {
			t.Fatalf("成员授权来源或角色名称错误: %+v", user)
		}
	}
	if !found {
		t.Fatal("成员目录缺少刚加入部门的账户")
	}
	// 部门禁止和个人禁止均优先于来自另一方的允许。
	check("/api/v1/roles", http.StatusForbidden)
	check("/api/v1/audit-logs", http.StatusForbidden)
	check("/api/v1/users", http.StatusOK)
	empty.Revision = saved.Revision
	cleared := request(http.MethodPut, empty, admin, http.StatusOK)
	if len(cleared.RoleIDs)+len(cleared.PermissionOverrides.Allow)+len(cleared.PermissionOverrides.Deny) != 0 {
		t.Fatalf("未清空部门授权: %+v", cleared)
	}
	check("/api/v1/users", http.StatusForbidden)
	check("/api/v1/roles", http.StatusForbidden)
	check("/api/v1/departments", http.StatusOK)
	check("/api/v1/audit-logs", http.StatusOK)
	var results []model.AuditResult
	if err := db.Model(&model.AuditLog{}).Where("resource_id = ? AND action = ?", id, "department.access.update").Pluck("result", &results).Error; err != nil ||
		!slices.Contains(results, model.AuditDenied) || !slices.Contains(results, model.AuditFailed) || !slices.Contains(results, model.AuditSucceeded) {
		t.Fatalf("部门授权未完整审计: %v %v", results, err)
	}
}
