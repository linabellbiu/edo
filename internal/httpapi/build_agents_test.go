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
	server := httptest.NewServer(router)
	defer server.Close()
	socket := dialRealtime(t, server.URL, endpoint+"/ws", stateSubprotocol, admin)
	defer socket.Close()
	readView := func() buildagent.View {
		t.Helper()
		var evt struct {
			Type string
			Data buildagent.View
		}
		_, payload, err := socket.ReadMessage()
		if err != nil || json.Unmarshal(payload, &evt) != nil || evt.Type != "snapshot" || strings.Contains(string(payload), "token") || strings.Contains(string(payload), "hash") {
			t.Fatalf("构建机快照内容或格式错误: %v", err)
		}
		return evt.Data
	}
	if len(readView().Nodes) != 0 {
		t.Fatal("空项目出现构建机")
	}
	created := performJSONRequest(t, router, http.MethodPost, endpoint, map[string]any{"expected_version": 0, "enabled": true, "capacity": 2, "load_limit": 62, "name": "internal"}, admin)
	var result struct {
		Token    string
		Settings buildagent.View
	}
	if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &result) != nil || result.Token == "" || result.Settings.Version != 1 || created.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("构建机登记失败", created.Code)
	}
	if view := readView(); view.Version != 1 || len(view.Nodes) != 1 || view.Nodes[0].Online {
		t.Fatal("构建机创建后没有推送等待连接状态")
	}
	beat := func(token string) int {
		r := httptest.NewRequest("POST", heartbeat, strings.NewReader(`{"platform":"linux/arm64","ready":true,"cpu":45,"memory":52}`))
		r.RemoteAddr = "192.168.1.15:4000"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Code
	}
	if beat(result.Token) != 200 {
		t.Fatal("心跳未被接收")
	}
	if view := readView(); len(view.Nodes) != 1 || !view.Nodes[0].Online || view.Nodes[0].LastSeen == nil {
		t.Fatal("无排队任务时也要推送构建机上线")
	}
	read := performJSONRequest(t, router, http.MethodGet, endpoint, nil, admin)
	var status buildagent.View
	if read.Code != 200 || json.Unmarshal(read.Body.Bytes(), &status) != nil || len(status.Nodes) != 1 || !status.Nodes[0].Online || status.Nodes[0].CPU != 45 || status.Nodes[0].LoadLimit != 62 || status.Nodes[0].EffectiveCapacity != 1 || strings.Contains(read.Body.String(), result.Token) {
		t.Fatal("构建机状态异常", read.Code)
	}
	if strings.Contains(read.Body.String(), "workspace_image") {
		t.Fatal("构建机状态不应包含运行镜像")
	}
	settings := map[string]any{"expected_version": 1, "enabled": true, "wait_seconds": 30, "heartbeat_seconds": 4, "offline_seconds": 12}
	for _, legacy := range []any{"alpine:3.22", "", nil} {
		settings["workspace_image"] = legacy
		res := performJSONRequest(t, router, http.MethodPut, endpoint, settings, admin)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "自定义构建") {
			t.Fatal("旧页面提交运行镜像时应拒绝保存并提示配置位置", res.Code)
		}
	}
	delete(settings, "workspace_image")
	update := performJSONRequest(t, router, http.MethodPut, endpoint, settings, admin)
	if update.Code != 200 || json.Unmarshal(update.Body.Bytes(), &result) != nil || !result.Settings.Enabled || result.Settings.Wait != 30 || result.Settings.Heartbeat != 4 || result.Settings.Offline != 12 {
		t.Fatal("热更新失败", update.Code)
	}
	// 只签发一种范围，旧页面提交的地址和无效类型都不能创建登记。
	add := map[string]any{"expected_version": 2, "enabled": true, "capacity": 2, "name": "internet", "endpoints": map[string]string{"private": "http://edo.lan:8080"}}
	if res := performJSONRequest(t, router, http.MethodPost, endpoint, add, admin); res.Code != 400 {
		t.Fatal("旧地址不应创建登记", res.Code)
	}
	delete(add, "endpoints")
	add["network"] = "all"
	if res := performJSONRequest(t, router, http.MethodPost, endpoint, add, admin); res.Code != 400 {
		t.Fatal("不应接受不受限的令牌", res.Code)
	}
	add["network"] = "public"
	res := performJSONRequest(t, router, http.MethodPost, endpoint, add, admin)
	var issued struct {
		Token, Network string
		Settings       buildagent.View
	}
	if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &issued) != nil || issued.Network != "public" || issued.Token == "" || len(issued.Settings.Nodes) != 2 || strings.Contains(res.Body.String(), `"tokens"`) || strings.Contains(res.Body.String(), "endpoints") {
		t.Fatal("应只返回所选类型的令牌", res.Code)
	}
	for _, test := range []struct {
		token, remote, forwarded string
		want                     int
	}{
		{result.Token, "192.168.0.5:4200", "", 200},
		{result.Token, "203.0.113.1:4300", "192.168.0.5", 403},
		{result.Token, "172.20.0.3:4200", "203.0.113.1", 403},
		{issued.Token, "203.0.113.1:4300", "", 200},
		{strings.Replace(result.Token, ".private.", ".public.", 1), "203.0.113.1:4300", "", 401},
	} {
		r := httptest.NewRequest("POST", "/api/v1/build-agent/verify", nil)
		r.RemoteAddr = test.remote
		r.Header.Set("Authorization", "Bearer "+test.token)
		r.Header.Set("X-Real-IP", test.forwarded)
		r.Header.Set("X-Forwarded-For", test.forwarded)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != test.want {
			t.Fatal("令牌范围或来源验证异常", w.Code, test.want)
		}
	}
	state := performJSONRequest(t, router, http.MethodGet, endpoint, nil, admin)
	if state.Code != 200 || strings.Contains(state.Body.String(), issued.Token) || strings.Contains(state.Body.String(), result.Token) || strings.Contains(state.Body.String(), "endpoints") {
		t.Fatal("常规设置不应返回令牌和地址")
	}
	// 已启用但尚未连接的构建机不需要先暂停。
	remove := func(id string, version int, actor *http.Cookie) *httptest.ResponseRecorder {
		return performJSONRequest(t, router, http.MethodDelete, endpoint+"/"+id, map[string]int{"expected_version": version}, actor)
	}
	waiting := issued.Settings.Nodes[1].ID
	if got := remove(waiting, 3, cookie); got.Code != http.StatusForbidden {
		t.Fatal("普通成员不可删除构建机", got.Code)
	}
	if got := remove(waiting, 2, admin); got.Code != http.StatusConflict {
		t.Fatal("过期版本不应删除构建机", got.Code)
	}
	var deleted struct{ Settings buildagent.View }
	got := remove(waiting, 3, admin)
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &deleted) != nil || deleted.Settings.Version != 4 ||
		len(deleted.Settings.Nodes) != 1 || deleted.Settings.Nodes[0].ID != status.Nodes[0].ID || beat(issued.Token) != 401 || beat(result.Token) != 200 {
		t.Fatal("应只删除目标构建机并撤销其令牌", got.Code)
	}
	if got := remove(status.Nodes[0].ID, 4, admin); got.Code != 200 || beat(result.Token) != 401 {
		t.Fatal("在线空闲构建机应能直接删除", got.Code)
	}
}
