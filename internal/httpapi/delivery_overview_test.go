package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"gorm.io/gorm"

	"edo/internal/config"
	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/pipeline"
)

func TestDeliveryOverviewRequiresScopeAndValidRange(t *testing.T) {
	router, closeTest := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		deps.Deployments = deployment.NewService(db, nil, nil, nil, nil, "", nil)
		deps.Docker = dockerengine.NewService(db, nil, config.Runtime{})
		deps.Pipelines = pipeline.NewService(db, nil, nil)
	})
	defer closeTest()
	login := performJSONRequest(t, router, http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "admin", "password": "correct horse battery staple"}, nil)
	if login.Code != 200 {
		t.Fatal(login.Code)
	}
	cookie := login.Result().Cookies()[0]
	for _, path := range []string{"/api/v1/pipeline-runs/overview", "/api/v1/deployments/overview", "/api/v1/deployments/overview/applications", "/api/v1/docker/containers/overview"} {
		if got := performJSONRequest(t, router, http.MethodGet, path, nil, nil); got.Code != http.StatusUnauthorized {
			t.Fatalf("%s 未登录读取: %d", path, got.Code)
		}
		if got := performJSONRequest(t, router, http.MethodGet, path, nil, cookie); got.Code != 200 || got.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s 读取失败: %d %s", path, got.Code, got.Body)
		}
		if path == "/api/v1/docker/containers/overview" {
			continue
		}
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s 缺少项目未拒绝: %d", path, response.Code)
		}
	}
	for _, path := range []string{"/api/v1/deployments/overview?days=1", "/api/v1/pipeline-runs/overview?days=365"} {
		if got := performJSONRequest(t, router, http.MethodGet, path, nil, cookie); got.Code != http.StatusBadRequest {
			t.Fatalf("未限制统计天数: %d", got.Code)
		}
	}
}
