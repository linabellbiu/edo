package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/dockerengine"
	hostmanager "edo/internal/host"
	"edo/internal/hostcredential"
	"edo/internal/model"
	"edo/internal/secret"
)

type localHostSSHProbe struct{ hostSudoHTTPProbe }

func (p *localHostSSHProbe) TestSSHConnection(ctx context.Context, in dockerengine.Input) (dockerengine.SSHConnectionTestResult, error) {
	result, err := p.hostSudoHTTPProbe.TestSSHConnection(ctx, in)
	if err == nil && result.Fingerprint == "" {
		result.Fingerprint = "SHA256:" + strings.Repeat("A", 43)
	}
	return result, err
}

func TestHostLocalSSHConfigurationAndPermissions(t *testing.T) {
	t.Setenv("EDO_HOST_ADDRESS", "10.1.0.10")
	var db *gorm.DB
	probe := &localHostSSHProbe{}
	keys, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, current *gorm.DB) {
		db = current
		deps.Hosts = hostmanager.NewService(current, keys, probe, nil)
	})
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	const id = model.BuiltinLocalHostID
	const path = "/api/v1/hosts/" + id
	const password = "fixture-host-password"
	get := func() hostResponse {
		t.Helper()
		res := performJSONRequest(t, router, http.MethodGet, path, nil, admin)
		var result struct {
			Host hostResponse `json:"host"`
		}
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), password) || json.Unmarshal(res.Body.Bytes(), &result) != nil {
			t.Fatalf("主机详情不符合预期 %d", res.Code)
		}
		return result.Host
	}
	load := func() model.Host {
		t.Helper()
		var h model.Host
		if err := db.Where("uuid = ?", id).First(&h).Error; err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := get()
	if h.Address != "10.1.0.10" || h.CredentialConfigured || load().Address != "" {
		t.Fatal("自动识别不得改写数据库或伪造 SSH 授权")
	}
	body := map[string]any{
		"name": h.Name, "bandwidth_ssh": true, "address": h.Address, "ssh_port": 22,
		"ssh_username": "deploy", "ssh_auth_type": "password", "ssh": map[string]any{"password": password},
		"use_sudo": true, "capability_kinds": []string{"docker"},
	}
	for _, missing := range []string{"update", "execute"} {
		permission := "cluster.update"
		if missing == "update" {
			permission = "cluster.execute"
		}
		name := "bw-no-" + missing
		role := createRoleForHTTPTest(t, router, admin, name, []string{"cluster.read", permission})
		createUserForHTTPTest(t, router, admin, name, database.DefaultDepartmentID, []string{role})
		cookie := loginForDepartmentTest(t, router, name)
		probeResult := performJSONRequest(t, router, http.MethodPost, path+"/test", body, cookie)
		clear := performJSONRequest(t, router, http.MethodPut, path, map[string]any{"name": h.Name, "bandwidth_ssh": false}, cookie)
		if probeResult.Code != http.StatusForbidden || clear.Code != http.StatusForbidden || probe.calls != 0 {
			t.Fatalf("缺少%s仍可管理 SSH %d %d", missing, probeResult.Code, clear.Code)
		}
	}
	response := performJSONRequest(t, router, http.MethodPost, path+"/test", body, admin)
	var tested hostmanager.TestResult
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &tested) != nil || tested.Token == "" || strings.Contains(response.Body.String(), password) || get().CredentialConfigured {
		t.Fatalf("SSH 预检不应保存或泄露凭据 %d", response.Code)
	}
	body["test_token"] = tested.Token
	response = performJSONRequest(t, router, http.MethodPut, path, body, admin)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), password) || strings.Contains(response.Body.String(), "ssh_credential_ciphertext") {
		t.Fatalf("SSH 保存异常 %d", response.Code)
	}
	t.Setenv("EDO_HOST_ADDRESS", "10.1.0.20")
	h = get()
	if h.Address != "10.1.0.10" || h.Mode != model.HostModeLocal || !h.CredentialConfigured || !h.UseSudo || len(h.Capabilities) != 1 || h.Capabilities[0].Kind != model.HostCapabilityDocker {
		t.Fatal("保存 SSH 后本机能力或已登记地址被改变")
	}
	stored := load()
	plain, err := keys.Decrypt(stored.SSHCredentialCiphertext, hostcredential.AAD(id))
	if err != nil || !strings.Contains(plain, password) || strings.Contains(stored.SSHCredentialCiphertext, password) {
		t.Fatal("认证信息未按主机加密")
	}
	if err := db.Create(&model.HostBandwidthBinding{HostID: id, PrimaryID: id, Fingerprint: stored.SSHHostKeyFingerprint}).Error; err != nil {
		t.Fatal(err)
	}
	edit := map[string]any{"name": "新名称", "capability_kinds": []string{"docker"}}
	response = performJSONRequest(t, router, http.MethodPut, path, edit, admin)
	if response.Code != http.StatusOK || load().SSHCredentialCiphertext != stored.SSHCredentialCiphertext {
		t.Fatalf("普通编辑破坏已有凭据 %d", response.Code)
	}
	edit["bandwidth_ssh"] = false
	if response = performJSONRequest(t, router, http.MethodPut, path, edit, admin); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "host_bandwidth_occupied") {
		t.Fatalf("带宽策略未保护 SSH 身份 %d", response.Code)
	}
	if err := db.Where("host_id = ?", id).Delete(&model.HostBandwidthBinding{}).Error; err != nil {
		t.Fatal(err)
	}
	response = performJSONRequest(t, router, http.MethodPut, path, edit, admin)
	h = get()
	if response.Code != http.StatusOK || h.CredentialConfigured || h.UseSudo || h.Address != "10.1.0.20" || h.SSHHostKeyFingerprint != "" || h.SSHUsername != "" || load().Address != "" {
		t.Fatalf("主动清除未生效 %d", response.Code)
	}
}
