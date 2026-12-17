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
	// 同一登记可选择两条线路，不重复占用名额，也不把令牌带入常规设置。
	add := map[string]any{"expected_version": 2, "enabled": true, "capacity": 2, "name": "dual", "endpoints": buildagent.Endpoints{Private: "http://user@lan"}}
	if res := performJSONRequest(t, router, http.MethodPost, endpoint, add, admin); res.Code != http.StatusBadRequest {
		t.Fatal("非法地址不应创建登记", res.Code)
	}
	add["endpoints"] = buildagent.Endpoints{Private: "http://edo.lan:8080", Public: "https://edo.example.org"}
	res := performJSONRequest(t, router, http.MethodPost, endpoint, add, admin)
	var issued struct {
		Tokens   []buildagent.AccessToken
		Settings buildagent.View
	}
	if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &issued) != nil || len(issued.Tokens) != 2 || len(issued.Settings.Nodes) != 2 {
		t.Fatal("内外网令牌签发异常", res.Code)
	}
	for _, option := range issued.Tokens {
		r := httptest.NewRequest("POST", "/api/v1/build-agent/verify", nil)
		r.Header.Set("Authorization", "Bearer "+option.Token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), issued.Settings.Nodes[1].ID) {
			t.Fatal("验证接口未返回同一构建机身份", w.Code)
		}
	}
	state := performJSONRequest(t, router, http.MethodGet, endpoint, nil, admin)
	if state.Code != 200 || strings.Contains(state.Body.String(), issued.Tokens[0].Token) || strings.Contains(state.Body.String(), issued.Tokens[1].Token) {
		t.Fatal("常规设置意外返回令牌")
	}
}
