package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"edo/internal/assistant"
)

func TestAssistantHTTPNeverReturnsSavedAPIKey(t *testing.T) {
	const path = "/api/v1/settings/assistant"
	const key = "fixture-only-model-key"
	f := newAssistantHTTPFixture(t)
	input := assistant.SettingsInput{Model: "fixture", BaseURL: "https://example.invalid/v1", APIKey: key}
	for _, method := range []string{http.MethodPut, http.MethodGet} {
		var body any
		if method == http.MethodPut {
			body = input
		}
		r := performJSONRequest(t, f.router, method, path, body, f.admin)
		var view assistant.SettingsView
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &view) != nil || !view.HasAPIKey ||
			strings.Contains(r.Body.String(), key) || strings.Contains(r.Body.String(), `"api_key":`) {
			t.Fatalf("%s 应仅返回密钥状态", method)
		}
	}
	// 已授权的管理员也不能通过旧入口读取密钥。
	r := performJSONRequest(t, f.router, http.MethodPost, path+"/api-key/reveal", map[string]uint64{"expected_version": 1}, f.admin)
	if r.Code != http.StatusNotFound || strings.Contains(r.Body.String(), key) {
		t.Fatalf("密钥原文入口应不存在，实际状态码 %d", r.Code)
	}
}
