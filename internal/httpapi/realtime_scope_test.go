package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/buildagent"
	"edo/internal/database"
	"edo/internal/model"
)

func TestStateWebSocketSeparatesSummaryAndObjectSubscribers(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, pool *gorm.DB) { deps = *value; db = pool })
	defer cleanup()
	server := httptest.NewServer(router)
	defer server.Close()
	rows := make([]model.KubernetesCluster, 2)
	for i := range rows {
		id := uuid.NewString()
		rows[i] = model.KubernetesCluster{ID: id, Name: id, DepartmentID: database.DefaultDepartmentID, ProjectID: database.GlobalDefaultProjectID(), Mode: model.KubernetesKubeconfig, IsActive: true}
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	conn := dialRealtime(t, server.URL, "/api/v1/events/ws", stateSubprotocol, realtimeLogin(t, router))
	defer conn.Close()
	var hello stateEvent
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != "resync" {
		t.Fatal(err)
	}
	subscribeTestScope(t, conn, 1, map[string][]string{"clusters": {rows[0].ID}, "summary": {"clusters"}})
	read := func() stateEvent {
		t.Helper()
		var event stateEvent
		if err := conn.ReadJSON(&event); err != nil || event.Type != "changed" {
			t.Fatal("未收到变化", event, err)
		}
		return event
	}
	deps.Realtime.Changed(t.Context(), "clusters", rows[1].ID)
	if event := read(); !slices.Equal(event.Summaries, []string{"clusters"}) || len(event.Resources) != 0 || len(event.Changes) != 0 {
		t.Fatalf("页外变化只能失效概览，不能暴露对象或唤醒列表 %+v", event)
	}
	deps.Realtime.Changed(t.Context(), "clusters", rows[0].ID)
	if event := read(); len(event.Summaries) != 1 || len(event.Changes) != 1 || event.Changes[0].ID != rows[0].ID {
		t.Fatalf("页内变化应同时命中列表和概览 %+v", event)
	}
	subscribeTestScope(t, conn, 2, map[string][]string{"clusters": {rows[1].ID}})
	deps.Realtime.Changed(t.Context(), "clusters", rows[0].ID)
	deps.Realtime.Changed(t.Context(), "clusters", rows[1].ID)
	if event := read(); len(event.Summaries) != 0 || len(event.Changes) != 1 || event.Changes[0].ID != rows[1].ID {
		t.Fatalf("切页后仍在使用旧范围 %+v", event)
	}
}

func TestVisibleResourceIDsCannotWidenReads(t *testing.T) {
	router, cleanup := newAuthTestRouter(t)
	defer cleanup()
	cookie := realtimeLogin(t, router)
	for _, path := range []string{"/applications", "/hosts", "/hosts/statuses", "/kubernetes/clusters", "/kubernetes/clusters/connection-statuses", "/pipeline-runs/latest-by-workflow", "/deployments/locations", "/deployment-plans", "/release-plans"} {
		response := performJSONRequest(t, router, http.MethodGet, "/api/v1"+path+"?ids=", nil, cookie)
		if response.Code != http.StatusBadRequest {
			t.Errorf("显式空筛选不应读取全部 %s %d", path, response.Code)
		}
	}
}

func TestBuildAgentPageValidation(t *testing.T) {
	if page, ok := parseAgentPage("2:10"); !ok || page.offset != 10 || page.limit != 10 {
		t.Fatal("第二页参数错误")
	}
	for _, key := range []string{"", "1", "0:10", "1:0", "1:101", "1000001:1", "1:10:0", "*"} {
		if _, ok := parseAgentPage(key); ok {
			t.Fatalf("不应接受无界页 %s", key)
		}
	}
}

func TestStateWebSocketReplacesBuildAgentPage(t *testing.T) {
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, _ *gorm.DB) {
		hub, err := buildagent.New(t.Context(), deps.Configurations, deps.Logger, false)
		if err != nil {
			t.Fatal(err)
		}
		deps.BuildAgents = hub
	})
	defer cleanup()
	cookie := realtimeLogin(t, router)
	const base = "/api/v1/settings/build-agents"
	var tokens []string
	for version, name := range []string{"first", "second"} {
		resp := performJSONRequest(t, router, http.MethodPost, base+"?page=1&page_size=1", map[string]any{
			"expected_version": version, "name": name, "enabled": true, "capacity": 2, "load_limit": 62,
		}, cookie)
		var saved struct {
			Token    string
			Settings buildagent.View
		}
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &saved) != nil || saved.Token == "" || saved.Settings.Total != version+1 || len(saved.Settings.Nodes) != 1 {
			t.Fatalf("保存构建机未按页返回，状态码 %d", resp.Code)
		}
		tokens = append(tokens, saved.Token)
	}
	server := httptest.NewServer(router)
	defer server.Close()
	conn := dialRealtime(t, server.URL, "/api/v1/events/ws", stateSubprotocol, cookie)
	defer conn.Close()
	var hello stateEvent
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != "resync" {
		t.Fatal("未收到状态连接握手", err)
	}
	page := func(revision uint64, selector string) {
		t.Helper()
		scope := map[string][]string{}
		if selector != "" {
			scope["build_agents"] = []string{selector}
		}
		subscribeTestScope(t, conn, revision, scope)
	}
	check := func(selector, name string, online bool) {
		t.Helper()
		var frame struct {
			Type, Resource, ID string
			Data               buildagent.View
		}
		_, body, err := conn.ReadMessage()
		if err != nil || json.Unmarshal(body, &frame) != nil || frame.Type != "snapshot" || frame.Resource != "build_agents" || frame.ID != selector || frame.Data.Total != 2 || len(frame.Data.Nodes) != 1 ||
			frame.Data.Nodes[0].Name != name || frame.Data.Nodes[0].Online != online || strings.Contains(string(body), "token") || strings.Contains(string(body), "hash") {
			t.Fatalf("构建机快照范围或状态不符，页 %s，读取错误 %v", selector, err)
		}
	}
	beat := func(index int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/build-agent/heartbeat", strings.NewReader(`{"platform":"linux/arm64","ready":true,"cpu":45,"memory":52}`))
		req.RemoteAddr = "192.168.1.15:4000"
		req.Header.Set("Authorization", "Bearer "+tokens[index])
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		if result.Code != http.StatusOK {
			t.Fatalf("测试心跳未受理，状态码 %d", result.Code)
		}
	}
	page(1, "1:1")
	check("1:1", "first", false)
	page(2, "2:1")
	check("2:1", "second", false)
	// 第一页心跳不能唤醒第二页。第二页心跳应直接带回本页的新状态。
	beat(0)
	beat(1)
	check("2:1", "second", true)
	page(3, "")
	beat(0)
	page(4, "1:1")
	check("1:1", "first", true)
}
