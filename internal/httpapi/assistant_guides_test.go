package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"edo/internal/assistant"
)

func TestAssistantManualReadAccessWithoutConfiguredModel(t *testing.T) {
	f := newAssistantHTTPFixture(t)
	const endpoint = "/api/v1/assistant/guides"
	for _, cookie := range []*http.Cookie{nil, f.session(t, false)} {
		for _, url := range []string{endpoint, endpoint + "/delivery"} {
			r := performJSONRequest(t, f.router, http.MethodGet, url, nil, cookie)
			if r.Code != http.StatusUnauthorized && r.Code != http.StatusForbidden {
				t.Fatalf("未授权请求未拦截: %s %d", url, r.Code)
			}
		}
	}
	index := performJSONRequest(t, f.router, http.MethodGet, endpoint, nil, f.admin)
	var entries []assistant.GuideSummary
	if index.Code != 200 || index.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(index.Body.Bytes(), &entries) != nil || len(entries) == 0 || strings.Contains(index.Body.String(), `"steps"`) {
		t.Fatalf("手册目录错误: %d", index.Code)
	}
	r := performJSONRequest(t, f.router, http.MethodGet, endpoint+"/delivery", nil, f.admin)
	var g assistant.Guide
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &g) != nil || g.Path != "/applications" || len(g.Steps) < 2 || g.Verification == "" || len(g.Problems) == 0 {
		t.Fatalf("离线手册不可用: %d", r.Code)
	}
	if r = performJSONRequest(t, f.router, http.MethodGet, endpoint+"/unknown", nil, f.admin); r.Code != 404 {
		t.Fatalf("未知手册错误: %d", r.Code)
	}
}
