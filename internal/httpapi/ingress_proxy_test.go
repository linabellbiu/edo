package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestIngressProxyPermissionsBeforeResourceAccess(t *testing.T) {
	router, closeTest := newAuthTestRouter(t)
	defer closeTest()
	admin := performJSONRequest(t, router, "POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": "correct horse battery staple"}, nil)
	if admin.Code != http.StatusOK {
		t.Fatal(admin.Code)
	}
	cookie := admin.Result().Cookies()[0]
	role := performJSONRequest(t, router, "POST", "/api/v1/roles", map[string]any{"name": "network-reader", "display_name": "网络查看", "permissions": []string{"kubernetes.network.read"}}, cookie)
	var payload struct {
		Role struct {
			ID string `json:"id"`
		} `json:"role"`
	}
	if role.Code != http.StatusCreated || json.Unmarshal(role.Body.Bytes(), &payload) != nil {
		t.Fatal(role.Code, role.Body.String())
	}
	created := performJSONRequest(t, router, "POST", "/api/v1/users", map[string]any{"username": "network-reader", "nickname": "网络查看", "password": "test-password", "role_ids": []string{payload.Role.ID}}, cookie)
	if created.Code != http.StatusCreated {
		t.Fatal(created.Code, created.Body.String())
	}
	joinCreatedUserProjectForTest(t, router, cookie, created, []string{payload.Role.ID})
	login := performJSONRequest(t, router, "POST", "/api/v1/auth/login", map[string]string{"username": "network-reader", "password": "test-password"}, nil)
	if login.Code != http.StatusOK {
		t.Fatal(login.Code)
	}
	session := login.Result().Cookies()[0]
	for _, path := range []string{"/api/v1/deployments/ingress-proxies/validate", "/api/v1/deployments/ingress-proxies"} {
		got := performJSONRequest(t, router, http.MethodPost, path, map[string]any{}, session)
		if got.Code != http.StatusForbidden {
			t.Fatalf("网络只读权限不应授权检查或创建: %s %d %s", path, got.Code, got.Body)
		}
		got = performJSONRequest(t, router, http.MethodPost, path, map[string]any{}, cookie)
		if got.Code != http.StatusBadRequest {
			t.Fatalf("无参数代理请求应被拒绝: %s %d %s", path, got.Code, got.Body)
		}
	}
	if got := performJSONRequest(t, router, http.MethodGet, "/api/v1/deployments/ingress-proxies/preview/unknown", nil, session); got.Code != http.StatusForbidden {
		t.Fatalf("仅网络权限不能核对 PR: %d", got.Code)
	}
}
