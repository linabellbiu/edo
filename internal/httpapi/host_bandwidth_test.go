package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	hostmanager "edo/internal/host"
	"edo/internal/model"
)

func TestHostBandwidthPoolLifecycle(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, current *gorm.DB) {
		db = current
		deps.Hosts = hostmanager.NewService(current, nil, nil, nil)
	})
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	role := createRoleForHTTPTest(t, router, admin, "bw-pool", []string{"cluster.read", "cluster.execute", "cluster.update"})
	user := createUserForHTTPTest(t, router, admin, "bandwidth-pool", database.DefaultDepartmentID, []string{role})
	project := createOrdinaryProjectForHTTPTest(t, router, admin, "带宽项目", database.DefaultDepartmentID)
	bindRoleAndProjectForHTTPTest(t, router, admin, user, role, project)
	otherProject := createOrdinaryProjectForHTTPTest(t, router, admin, "其他项目", database.DefaultDepartmentID)
	bindRoleAndProjectForHTTPTest(t, router, admin, user, role, otherProject)
	cookie := loginForDepartmentTest(t, router, "bandwidth-pool")
	testProjectScopes.Store(cookie.Value, project)
	const base = "/api/v1/hosts/bandwidth/pools"
	request := func(method, path string, body any, status int) string {
		t.Helper()
		r := performJSONRequest(t, router, method, base+path, body, cookie)
		if r.Code != status || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s 期望 %d，实际 %d %s", method, path, status, r.Code, r.Body)
		}
		return r.Body.String()
	}
	change := func(method, path string, body any, status int) hostmanager.BandwidthPool {
		t.Helper()
		var out struct {
			Pool hostmanager.BandwidthPool `json:"pool"`
		}
		if err := json.Unmarshal([]byte(request(method, path, body, status)), &out); err != nil || out.Pool.Version == "" || out.Pool.ID == "" {
			t.Fatalf("带宽池缺少标识或版本 %v", err)
		}
		return out.Pool
	}
	// 仅操作停用中的池，不请求真实网卡或启动限速。
	request(http.MethodPost, "", gin.H{"name": "", "total_mbps": 20}, http.StatusBadRequest)
	request(http.MethodPost, "", gin.H{"name": "受限", "total_mbps": 20, "unexpected": true}, http.StatusBadRequest)
	request(http.MethodPost, "", gin.H{"name": strings.Repeat(" ", 256<<10) + "超出请求大小", "total_mbps": 20}, http.StatusBadRequest)
	pool := change(http.MethodPost, "", gin.H{"name": "共享带宽", "total_mbps": 20}, http.StatusCreated)
	path := "/" + pool.ID
	if pool.Mode != "none" || pool.TotalMbps != 20 || len(pool.Members) != 0 || !strings.Contains(request(http.MethodGet, "", nil, http.StatusOK), pool.ID) {
		t.Fatal("新建带宽池必须可见且默认不限速")
	}
	request(http.MethodPost, "", gin.H{"name": pool.Name, "total_mbps": 20}, http.StatusBadRequest)
	if strings.Contains(request(http.MethodGet, "?project_id="+otherProject, nil, http.StatusOK), pool.ID) {
		t.Fatal("带宽池跨项目可见")
	}
	request(http.MethodPut, path+"?project_id="+otherProject, pool, http.StatusNotFound)
	request(http.MethodPost, "?project_id="+uuid.NewString(), gin.H{"name": "其他", "total_mbps": 20}, http.StatusForbidden)
	request(http.MethodPut, path, gin.H{"name": pool.Name, "total_mbps": 20, "version": pool.Version}, http.StatusBadRequest)
	request(http.MethodPut, path, gin.H{"mode": "none", "id": uuid.NewString(), "version": pool.Version}, http.StatusBadRequest)
	// 500 个 UUID 的请求超过旧上限，应到达主机可见性校验。第 501 个必须在查主机前被拒绝。
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = uuid.NewString()
	}
	request(http.MethodPost, path+"/members", gin.H{"action": "add", "version": pool.Version, "host_ids": ids[:500]}, http.StatusNotFound)
	request(http.MethodPost, path+"/members", gin.H{"action": "add", "version": pool.Version, "host_ids": ids}, http.StatusBadRequest)
	membership := hostmanager.BandwidthMembership{Action: "add", Version: pool.Version, HostIDs: []string{model.BuiltinLocalHostID}}
	pool = change(http.MethodPost, path+"/members", membership, http.StatusOK)
	if len(pool.Members) != 1 || pool.Members[0].HostID != model.BuiltinLocalHostID || pool.Members[0].Transport != "local" {
		t.Fatal("缺少本机关联或错误地要求 SSH")
	}
	request(http.MethodDelete, path+"?version="+pool.Version, nil, http.StatusConflict)
	if !strings.Contains(request(http.MethodPost, path+"/members", membership, http.StatusConflict), "host_bandwidth_version") {
		t.Fatal("过期版本缺少冲突标识")
	}
	for _, mode := range []string{"manual", "dynamic"} {
		pool.Mode = mode
		request(http.MethodPut, path, pool, http.StatusBadRequest)
	}
	pool.Mode, pool.Name, pool.TotalMbps = "none", "办公带宽", 30
	pool = change(http.MethodPut, path, pool, http.StatusOK)
	if pool.Name != "办公带宽" || pool.TotalMbps != 30 {
		t.Fatal("带宽修改未生效")
	}
	membership.Action, membership.Version = "remove", pool.Version
	pool = change(http.MethodPost, path+"/members", membership, http.StatusOK)
	request(http.MethodDelete, path, nil, http.StatusConflict)
	if request(http.MethodDelete, path+"?version="+pool.Version, nil, http.StatusNoContent) != "" {
		t.Fatal("删除成功后不应有响应体")
	}
	request(http.MethodDelete, path+"?version="+pool.Version, nil, http.StatusNotFound)
	var actions []string
	if err := db.Model(&model.AuditLog{}).Where("resource_type = ? AND resource_id = ? AND result = ? AND actor_user_id = ?", "host_bandwidth_pool", pool.ID, model.AuditSucceeded, user).Order("id").Pluck("action", &actions).Error; err != nil || !slices.Equal(actions, []string{"host.bandwidth.pool.create", "host.bandwidth.pool.members", "host.bandwidth.pool.update", "host.bandwidth.pool.members", "host.bandwidth.pool.delete"}) {
		t.Fatalf("带宽写操作缺少审计记录 %v %v", actions, err)
	}
}

func TestHostBandwidthAuthorizationAndSafeOutput(t *testing.T) {
	t.Setenv("EDO_HOST_NETWORK_PREVIEW", "en0=192.0.2.4")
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
	const pools = "/api/v1/hosts/bandwidth/pools"
	const network = "/api/v1/hosts/" + model.BuiltinLocalHostID + "/bandwidth/network"
	for _, endpoint := range []string{path, pools, network} {
		if got := performJSONRequest(t, router, http.MethodGet, endpoint, nil, nil); got.Code != http.StatusUnauthorized {
			t.Fatalf("匿名访问 %s 返回 %d", endpoint, got.Code)
		}
	}
	for _, tc := range []struct {
		name    string
		perms   []string
		allowed bool
	}{
		{"read", []string{"cluster.read"}, false},
		{"edit", []string{"cluster.read", "cluster.update"}, false},
		{"probe", []string{"cluster.read", "cluster.execute"}, false},
		{"write-only", []string{"cluster.execute", "cluster.update"}, false},
		{"manage", []string{"cluster.read", "cluster.execute", "cluster.update"}, true},
	} {
		role := createRoleForHTTPTest(t, router, admin, "bw-"+tc.name, tc.perms)
		name := "bandwidth-" + tc.name
		createUserForHTTPTest(t, router, admin, name, database.DefaultDepartmentID, []string{role})
		cookie := loginForDepartmentTest(t, router, name)
		for _, item := range []struct {
			method, path string
			status       int
		}{
			{http.MethodGet, network, http.StatusOK},
			{http.MethodGet, path + "/network?interface=lo", http.StatusBadRequest},
			{http.MethodGet, pools, http.StatusOK},
			{http.MethodPost, pools, http.StatusBadRequest},
			{http.MethodPut, pools + "/" + host.ID, http.StatusBadRequest},
			{http.MethodDelete, pools + "/" + host.ID, http.StatusNotFound},
			{http.MethodPost, pools + "/" + host.ID + "/members", http.StatusNotFound},
		} {
			got := performJSONRequest(t, router, item.method, item.path, gin.H{}, cookie)
			want := item.status
			if !tc.allowed {
				want = http.StatusForbidden
			}
			if got.Code != want || tc.allowed && got.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("权限边界 %s %s %s 期望 %d，实际 %d %s", name, item.method, item.path, want, got.Code, got.Body)
			}
			if tc.allowed && item.path == network {
				var data struct {
					Network hostmanager.BandwidthNetwork `json:"network"`
				}
				if err := json.Unmarshal(got.Body.Bytes(), &data); err != nil || !data.Network.ReadOnly || data.Network.Transport != "local" || data.Network.Interface != "en0" || data.Network.Address != "192.0.2.4" || !slices.Contains(data.Network.BypassCIDRs, "10.0.0.0/8") {
					t.Fatalf("本机出口信息不完整 %v %s", err, got.Body)
				}
			}
		}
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
