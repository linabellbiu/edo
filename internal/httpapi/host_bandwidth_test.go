package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	hostmanager "edo/internal/host"
	"edo/internal/model"
)

func TestHostBandwidthAuthorizationAndSafeOutput(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, current *gorm.DB) {
		db = current
		deps.Hosts = hostmanager.NewService(current, nil, nil, nil)
	})
	defer cleanup()
	host := model.Host{ID: uuid.NewString(), Name: "待调度主机", Address: "192.0.2.211", Mode: model.HostModeSSH, IsActive: true, SSHUsername: "internal-user", SSHHostKeyFingerprint: "private-pin", SSHCredentialCiphertext: "private-cipher"}
	if err := db.Create(&host).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilitySSH}).Error; err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/hosts/" + host.ID + "/bandwidth"
	admin := loginForDepartmentTest(t, router, "admin")
	if got := performJSONRequest(t, router, http.MethodGet, path, nil, nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("匿名访问 %d", got.Code)
	}
	for _, tc := range []struct {
		name    string
		perms   []string
		allowed bool
	}{
		{"read", []string{"cluster.read"}, false},
		{"edit", []string{"cluster.read", "cluster.update"}, false},
		{"probe", []string{"cluster.read", "cluster.execute"}, false},
		{"manage", []string{"cluster.read", "cluster.execute", "cluster.update"}, true},
	} {
		role := createRoleForHTTPTest(t, router, admin, "bw-"+tc.name, tc.perms)
		name := "bandwidth-" + tc.name
		createUserForHTTPTest(t, router, admin, name, database.DefaultDepartmentID, []string{role})
		cookie := loginForDepartmentTest(t, router, name)
		list := performJSONRequest(t, router, http.MethodGet, "/api/v1/hosts/bandwidth", nil, cookie)
		r := performJSONRequest(t, router, http.MethodGet, path, nil, cookie)
		save := performJSONRequest(t, router, http.MethodPut, path, map[string]any{"version": ""}, cookie)
		if !tc.allowed {
			if list.Code != http.StatusForbidden || r.Code != http.StatusForbidden || save.Code != http.StatusForbidden {
				t.Fatalf("权限边界 %s: %d %d", name, r.Code, save.Code)
			}
			continue
		}
		if list.Code != http.StatusOK || list.Header().Get("Cache-Control") != "no-store" || !strings.Contains(list.Body.String(), host.ID) || !strings.Contains(list.Body.String(), model.BuiltinLocalHostID) {
			t.Fatalf("统一主机目录不完整 %d %s", list.Code, list.Body.String())
		}
		if r.Code != http.StatusOK || save.Code != http.StatusBadRequest || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("授权或启停参数错误 %d %d %s", r.Code, save.Code, r.Body)
		}
		for _, sensitive := range []string{host.SSHUsername, host.Address, host.SSHCredentialCiphertext, host.SSHHostKeyFingerprint, "VerifiedAt", "Bytes"} {
			if strings.Contains(list.Body.String(), sensitive) || strings.Contains(r.Body.String(), sensitive) {
				t.Fatal("响应泄露内部信息")
			}
		}
		var body struct {
			Bandwidth hostmanager.BandwidthView `json:"bandwidth"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || body.Bandwidth.PrimaryID != host.ID || body.Bandwidth.Enabled || body.Bandwidth.TotalMbps != 20 {
			t.Fatalf("默认策略错误 %v %s", err, r.Body)
		}
		stale := performJSONRequest(t, router, http.MethodPut, path, map[string]any{"version": "old", "enabled": false}, cookie)
		if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "host_bandwidth_version") {
			t.Fatalf("旧版本写入错误 %d %s", stale.Code, stale.Body)
		}
		if err := db.Model(&host).Update("department_id", uuid.NewString()).Error; err != nil {
			t.Fatal(err)
		}
		if list = performJSONRequest(t, router, http.MethodGet, "/api/v1/hosts/bandwidth", nil, cookie); list.Code != http.StatusOK || strings.Contains(list.Body.String(), host.ID) {
			t.Fatalf("跨部门目录泄露 %d %s", list.Code, list.Body.String())
		}
		if r = performJSONRequest(t, router, http.MethodGet, path, nil, cookie); r.Code != http.StatusNotFound || strings.Contains(r.Body.String(), host.ID) {
			t.Fatalf("跨部门响应 %d %s", r.Code, r.Body)
		}
	}
}
