package httpapi

import (
	"context"
	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// projectAdminRoleForTest 创建测试用的项目及基础设施管理员角色，不含高风险 K3s 卸载与平台账号安全权限。
func projectAdminRoleForTest(t *testing.T, deps Dependencies) string {
	t.Helper()
	permissions := make([]string, 0, len(access.Catalog()))
	for _, item := range access.Catalog() {
		if strings.HasPrefix(item.Code, "delivery.") || item.Code == access.PermissionK3sUninstall {
			continue
		}
		prefix, _, _ := strings.Cut(item.Code, ".")
		switch prefix {
		case "system", "user", "role", "department", "organization", "identity", "audit", "credential", "config", "monitor":
			continue
		}
		if item.Code == access.PermissionAssistantPlatformRead || item.Code == access.PermissionAssistantAPIKeyRead || item.Code == "project.create" {
			continue
		}
		permissions = append(permissions, item.Code)
	}
	role, err := deps.Access.CreateRole(context.Background(), access.RoleInput{Name: "project-admin-" + uuid.NewString(), DisplayName: "项目管理员", Permissions: permissions})
	if err != nil {
		t.Fatal(err)
	}
	return role.ID
}

func createOrdinaryProjectForHTTPTest(t *testing.T, router http.Handler, admin *http.Cookie, name, departmentID string) string {
	t.Helper()
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/projects", map[string]string{"name": name, "department_id": departmentID}, admin)
	var payload struct{ Project struct{ ID string } }
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &payload) != nil || payload.Project.ID == "" {
		t.Fatalf("创建普通项目失败: %d %s", response.Code, response.Body.String())
	}
	return payload.Project.ID
}

func grantProjectMembershipForTest(t *testing.T, deps Dependencies, user *model.User) {
	t.Helper()
	ctx := context.Background()
	role, err := deps.Access.CreateRole(ctx, access.RoleInput{Name: "member-" + user.ID, DisplayName: "项目基本成员", Permissions: []string{"project.read"}})
	if err != nil {
		t.Fatal(err)
	}
	actor := &model.User{ID: "test-superuser", DepartmentID: user.DepartmentID, IsSuperuser: true}
	if err = grantProjectRole(ctx, deps.Access, actor, database.DefaultProjectID(user.DepartmentID), user.ID, role.ID); err != nil {
		t.Fatal(err)
	}
}

func joinCreatedUserProjectForTest(t *testing.T, router http.Handler, admin *http.Cookie, response *httptest.ResponseRecorder, roleIDs []string) {
	t.Helper()
	var user struct {
		User struct{ ID, DepartmentID string }
	}
	// 这里直接按 API 字段读取，不依赖登录态自动继承。
	var payload struct {
		User struct {
			ID           string `json:"id"`
			DepartmentID string `json:"department_id"`
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	user.User.ID = payload.User.ID
	user.User.DepartmentID = payload.User.DepartmentID
	roles := performJSONRequest(t, router, http.MethodGet, "/api/v1/roles", nil, admin)
	var catalog struct {
		Roles []struct {
			ID          string
			Permissions []string
		}
	}
	if err := json.Unmarshal(roles.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	codes := []string{"project.read"}
	for _, role := range catalog.Roles {
		for _, id := range roleIDs {
			if role.ID == id {
				for _, code := range role.Permissions {
					if access.ProjectPermission(code) {
						codes = append(codes, code)
					}
				}
			}
		}
	}
	role := createRoleForHTTPTest(t, router, admin, "project-"+user.User.ID, codes)
	bindRoleAndProjectForHTTPTest(t, router, admin, user.User.ID, role, database.DefaultProjectID(user.User.DepartmentID))
}

// bindRoleAndProjectForHTTPTest 绑定全局角色及普通项目；默认项目由无普通成员关系的用户自动取得。
// 角色本身不归属项目：项目访问与角色分别保存，二者同时具备才在项目内生效。
func bindRoleAndProjectForHTTPTest(t *testing.T, router http.Handler, actor *http.Cookie, userID, roleID, projectID string) {
	t.Helper()
	list := performJSONRequest(t, router, http.MethodGet, "/api/v1/users?limit=200", nil, actor)
	var payload struct {
		Users []struct {
			ID         string   `json:"id"`
			RoleIDs    []string `json:"role_ids"`
			ProjectIDs []string `json:"project_ids"`
		} `json:"users"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &payload); err != nil {
		t.Fatalf("读取用户访问失败: %v", err)
	}
	var roles, projects []string
	found := false
	for _, item := range payload.Users {
		if item.ID == userID {
			found = true
			roles = slices.Clone(item.RoleIDs)
			projects = slices.Clone(item.ProjectIDs)
		}
	}
	if !found {
		t.Fatalf("用户不在可管理列表中: %s", userID)
	}
	// roleID 为空表示只调整项目访问范围，保留用户现有角色。
	if roleID != "" && !slices.Contains(roles, roleID) {
		roles = append(roles, roleID)
	}
	projects = slices.DeleteFunc(projects, func(id string) bool { return id == database.GlobalDefaultProjectID() })
	if projectID != database.GlobalDefaultProjectID() && !slices.Contains(projects, projectID) {
		projects = append(projects, projectID)
	}
	response := performJSONRequest(t, router, http.MethodPut, "/api/v1/users/"+userID+"/access", map[string]any{
		"role_ids": roles, "allow": []string{}, "deny": []string{}, "project_ids": projects,
	}, actor)
	if response.Code != http.StatusNoContent {
		t.Fatalf("绑定角色与项目访问失败: status=%d body=%s", response.Code, response.Body.String())
	}
}
