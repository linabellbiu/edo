package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"edo/internal/access"
	"edo/internal/assistant"
	"edo/internal/model"
)

func TestAssistantHTTPRevealAPIKey(t *testing.T) {
	const path = "/api/v1/settings/assistant"
	const key = "fixture-only-model-key"
	f := newAssistantHTTPFixture(t)
	input := assistant.SettingsInput{Model: "fixture", BaseURL: "https://example.invalid/v1", APIKey: key}
	saved := performJSONRequest(t, f.router, http.MethodPut, path, input, f.admin)
	var view assistant.SettingsView
	if saved.Code != http.StatusOK || json.Unmarshal(saved.Body.Bytes(), &view) != nil || !view.HasAPIKey ||
		strings.Contains(saved.Body.String(), key) || strings.Contains(saved.Body.String(), `"api_key":`) {
		t.Fatal("保存设置应仅返回密钥状态")
	}
	reveal := func(cookie *http.Cookie, version uint64, want int) {
		t.Helper()
		r := performJSONRequest(t, f.router, http.MethodPost, path+"/api-key/reveal", map[string]uint64{"expected_version": version}, cookie)
		if r.Code != want {
			t.Fatalf("查看密钥响应状态错误，期望 %d，实际 %d", want, r.Code)
		}
		if want != http.StatusOK {
			if strings.Contains(r.Body.String(), key) || strings.Contains(r.Body.String(), `"api_key":`) {
				t.Fatal("查看失败泄露密钥")
			}
			return
		}
		var payload map[string]string
		if r.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(r.Body.Bytes(), &payload) != nil ||
			len(payload) != 1 || payload["api_key"] != key {
			t.Fatal("授权查看应仅返回对应版本的密钥且禁止缓存")
		}
	}
	reveal(nil, view.Version, http.StatusUnauthorized)
	reveal(f.admin, 0, http.StatusBadRequest)
	reveal(f.admin, view.Version+1, http.StatusConflict)
	reveal(f.admin, view.Version, http.StatusOK)
	cookie := f.session(t, false)
	session, err := f.deps.Sessions.Get(t.Context(), cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	permissions := []string{access.PermissionConfigRead, access.PermissionConfigUpdate, access.PermissionAssistantAPIKeyRead}
	for i := range permissions {
		allowed := append([]string{}, permissions[:i]...)
		allowed = append(allowed, permissions[i+1:]...)
		if err := f.deps.Access.SetUserPermissions(t.Context(), session.UserID, access.UserPermissionOverrides{Allow: allowed}); err != nil {
			t.Fatal(err)
		}
		reveal(cookie, view.Version, http.StatusForbidden)
	}
	if err := f.deps.Access.SetUserPermissions(t.Context(), session.UserID, access.UserPermissionOverrides{Allow: permissions}); err != nil {
		t.Fatal(err)
	}
	reveal(cookie, view.Version, http.StatusOK)
	// 即使 Casbin 缓存还保留授权，当前数据库中的拒绝也应立即生效。
	if err := f.db.Model(&model.UserPermission{}).Where("user_id = ? AND permission = ?", session.UserID, access.PermissionAssistantAPIKeyRead).Update("effect", model.PermissionDeny).Error; err != nil {
		t.Fatal(err)
	}
	reveal(cookie, view.Version, http.StatusForbidden)
	read := performJSONRequest(t, f.router, http.MethodGet, path, nil, f.admin)
	if read.Code != http.StatusOK || strings.Contains(read.Body.String(), key) || strings.Contains(read.Body.String(), `"api_key":`) {
		t.Fatal("查看后普通设置接口泄露密钥")
	}
	input.APIKey, input.ClearAPIKey, input.ExpectedVersion = "", true, view.Version
	cleared := f.save(t, input)
	reveal(f.admin, cleared.Version, http.StatusConflict)

	var logs []model.AuditLog
	if err := f.db.Where("action = ?", assistant.RevealAPIKeyAction).Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	results := map[model.AuditResult]int{}
	for _, log := range logs {
		if log.ActorUserID == nil || strings.Contains(string(log.Metadata), key) {
			t.Fatal("查看审计缺少操作者或包含密钥")
		}
		results[log.Result]++
	}
	if results[model.AuditSucceeded] != 2 || results[model.AuditDenied] != 4 || results[model.AuditFailed] != 3 {
		t.Fatalf("查看成功、拒绝和失败均应只审计一次，实际 %v", results)
	}
}
