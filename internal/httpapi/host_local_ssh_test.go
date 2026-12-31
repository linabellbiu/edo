package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"

	hostmanager "edo/internal/host"
	"edo/internal/model"
)

func TestHostLocalSSHRemovedAndLegacyDataPreserved(t *testing.T) {
	t.Setenv("EDO_HOST_ADDRESS", "10.1.0.10")
	const id = model.BuiltinLocalHostID
	const path = "/api/v1/hosts/" + id
	var db *gorm.DB
	probe := &hostSudoHTTPProbe{}
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, current *gorm.DB) {
		db = current
		deps.Hosts = hostmanager.NewService(current, nil, probe, nil)
	})
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	if err := db.Model(&model.Host{}).Where("uuid = ?", id).Updates(map[string]any{
		"address": "legacy.example", "ssh_port": 2222, "ssh_username": "legacy-login", "ssh_auth_type": model.SSHAuthPassword,
		"ssh_host_key_fingerprint": "legacy-pin", "ssh_credential_ciphertext": "legacy-cipher",
	}).Error; err != nil {
		t.Fatal(err)
	}
	load := func() model.Host {
		t.Helper()
		var h model.Host
		if err := db.Where("uuid = ?", id).First(&h).Error; err != nil {
			t.Fatal(err)
		}
		return h
	}
	before := load()
	assertLocal := func(body []byte, address string) {
		t.Helper()
		var result struct {
			Host hostResponse `json:"host"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		h := result.Host
		if h.ID != id || h.Address != address || h.SSHPort != 0 || h.SSHUsername != "" || h.SSHAuthType != "" || h.SSHHostKeyFingerprint != "" || h.CredentialConfigured || h.UseSudo || strings.Contains(string(body), "legacy-") {
			t.Fatal("返回了旧连接信息或未正确使用自动识别地址")
		}
	}
	read := performJSONRequest(t, router, http.MethodGet, path, nil, admin)
	if read.Code != http.StatusOK {
		t.Fatalf("旧密文不应影响读取 %d", read.Code)
	}
	assertLocal(read.Body.Bytes(), "10.1.0.10")
	if h := toHostResponse(hostmanager.Detail{Host: before, UseSudo: true}); h.Address != "10.1.0.10" || h.SSHUsername != "" || h.SSHPort != 0 || h.CredentialConfigured || h.UseSudo {
		t.Fatal("主机组原始记录未清除旧连接信息")
	}
	for _, value := range []any{true, false, nil} {
		req := map[string]any{"name": "失效编辑", "bandwidth_ssh": value, "address": "192.0.2.33", "ssh_username": "old", "ssh": map[string]any{"password": "legacy-password"}}
		for _, route := range []struct{ method, url string }{{http.MethodPost, path + "/test"}, {http.MethodPut, path}, {http.MethodPost, "/api/v1/hosts/test"}, {http.MethodPost, "/api/v1/hosts"}} {
			res := performJSONRequest(t, router, route.method, route.url, req, admin)
			if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "invalid_request") || strings.Contains(res.Body.String(), "legacy-password") {
				t.Fatalf("不再支持的 SSH 配置应被明确拒绝 %s %d", route.url, res.Code)
			}
		}
	}
	if probe.calls != 0 || load().Name != before.Name {
		t.Fatal("废弃参数触发了 SSH 连接或修改")
	}
	t.Setenv("EDO_HOST_ADDRESS", "")
	updated := performJSONRequest(t, router, http.MethodPut, path, map[string]any{"name": "部署主机", "capability_kinds": []string{"docker"}}, admin)
	if updated.Code != http.StatusOK {
		t.Fatalf("普通编辑失败 %d", updated.Code)
	}
	assertLocal(updated.Body.Bytes(), "")
	after := load()
	if after.Name != "部署主机" || after.Address != before.Address || after.SSHUsername != before.SSHUsername || after.SSHPort != before.SSHPort || after.SSHHostKeyFingerprint != before.SSHHostKeyFingerprint || after.SSHCredentialCiphertext != before.SSHCredentialCiphertext || after.SSHAuthType != before.SSHAuthType {
		t.Fatal("普通编辑不得改写旧内置 SSH 信息")
	}
}
