package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/gorm"

	"edo/internal/buildagent"
)

func TestBuildAgentProjectSettingsAndMachineAuth(t *testing.T) {
	router, closeTest := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		hub, err := buildagent.New(t.Context(), deps.Configurations, deps.Logger, false)
		if err != nil {
			t.Fatal(err)
		}
		deps.BuildAgents = hub
	})
	defer closeTest()
	const endpoint = "/api/v1/settings/build-agents"
	const heartbeat = "/api/v1/build-agent/heartbeat"
	admin := loginForDepartmentTest(t, router, "admin")
	if res := performJSONRequest(t, router, http.MethodGet, endpoint, nil, nil); res.Code != 401 {
		t.Fatal(res.Code)
	}
	if res := performJSONRequest(t, router, http.MethodPost, heartbeat, nil, admin); res.Code != 401 {
		t.Fatal("用户会话不可代替构建机令牌", res.Code)
	}
	viewer := performJSONRequest(t, router, http.MethodPost, "/api/v1/users", map[string]any{"username": "agent-viewer", "nickname": "普通成员", "password": "correct horse battery staple"}, admin)
	if viewer.Code != 201 {
		t.Fatal(viewer.Code)
	}
	cookie := loginForDepartmentTest(t, router, "agent-viewer")
	if res := performJSONRequest(t, router, http.MethodPost, endpoint, nil, cookie); res.Code != 403 {
		t.Fatal("普通成员不可接入构建机", res.Code)
	}
	created := performJSONRequest(t, router, http.MethodPost, endpoint, map[string]any{"expected_version": 0, "enabled": true, "capacity": 2, "load_limit": 62, "name": "internal"}, admin)
	var result struct {
		Token    string
		Settings buildagent.View
	}
	if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &result) != nil || result.Token == "" || result.Settings.Version != 1 || created.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("构建机登记失败", created.Code)
	}
	beat := func(token string) int {
		r := httptest.NewRequest("POST", heartbeat, strings.NewReader(`{"platform":"linux/arm64","ready":true,"cpu":45,"memory":52}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Code
	}
	if beat(result.Token) != 200 {
		t.Fatal("心跳未被接收")
	}
	read := performJSONRequest(t, router, http.MethodGet, endpoint, nil, admin)
	var status buildagent.View
	if read.Code != 200 || json.Unmarshal(read.Body.Bytes(), &status) != nil || len(status.Nodes) != 1 || !status.Nodes[0].Online || status.Nodes[0].CPU != 45 || status.Nodes[0].LoadLimit != 62 || status.Nodes[0].EffectiveCapacity != 1 || strings.Contains(read.Body.String(), result.Token) {
		t.Fatal("构建机状态异常", read.Code)
	}
	update := performJSONRequest(t, router, http.MethodPut, endpoint, map[string]any{"expected_version": 1, "enabled": true, "wait_seconds": 30, "heartbeat_seconds": 4, "offline_seconds": 12, "workspace_image": "alpine:3.22"}, admin)
	if update.Code != 200 || json.Unmarshal(update.Body.Bytes(), &result) != nil || !result.Settings.Enabled || result.Settings.Wait != 30 || result.Settings.Heartbeat != 4 || result.Settings.Offline != 12 {
		t.Fatal("热更新失败", update.Code)
	}
}
