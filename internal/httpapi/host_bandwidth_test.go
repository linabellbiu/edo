package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	hostmanager "edo/internal/host"
	"edo/internal/model"
	"edo/internal/projectresource"
)

func newHostBandwidthTestRouter(t *testing.T) (http.Handler, *gorm.DB) {
	t.Helper()
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, current *gorm.DB) {
		db = current
		deps.Hosts = hostmanager.NewService(current, nil, nil, nil)
		deps.ProjectResources = projectresource.New(current, deps.Access, deps.Logger)
	})
	t.Cleanup(cleanup)
	return router, db
}

func TestHostBandwidthStateStream(t *testing.T) {
	var deps Dependencies
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, _ *gorm.DB) { deps = *value })
	defer cleanup()
	server := httptest.NewServer(router)
	defer server.Close()
	user, err := deps.Accounts.CreateUser(t.Context(), "bw-ws", "带宽管理员", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	grantProjectMembershipForTest(t, deps, user)
	if err := deps.Access.SetUserPermissions(t.Context(), user.ID, access.UserPermissionOverrides{Allow: []string{access.PermissionHostBandwidthManage}}); err != nil {
		t.Fatal(err)
	}
	conn := dialRealtime(t, server.URL, "/api/v1/events/ws", stateSubprotocol, loginForDepartmentTest(t, router, user.Username))
	defer conn.Close()
	var event stateEvent
	if err := conn.ReadJSON(&event); err != nil || event.Type != "resync" {
		t.Fatal("带宽管理应能单独建立状态连接", err)
	}
	id := uuid.NewString()
	subscribeTestScope(t, conn, 1, map[string][]string{"host_bandwidth": {id}, "health": {"*"}})
	// 空带宽已删除时没有可供查询的归属记录，订阅者仍应收到变更。
	deps.Realtime.Changed(t.Context(), "health", "")
	deps.Realtime.Changed(t.Context(), "host_bandwidth", id)
	if err := conn.ReadJSON(&event); err != nil || !slices.Equal(event.Resources, []string{"host_bandwidth"}) || len(event.Changes) != 1 || event.Changes[0].ID != id {
		t.Fatalf("仅有带宽权限时应只收到指定带宽的变更 %v %+v", err, event)
	}
}

func TestHostBandwidthPoolAcrossDepartments(t *testing.T) {
	router, db := newHostBandwidthTestRouter(t)
	admin := loginForDepartmentTest(t, router, "admin")
	role := createRoleForHTTPTest(t, router, admin, "bw-scope", []string{"cluster.read", "cluster.execute", "cluster.update"})
	createUserForHTTPTest(t, router, admin, "bw-department", database.DefaultDepartmentID, []string{role})
	ordinary := loginForDepartmentTest(t, router, "bw-department")
	manage := createRoleForHTTPTest(t, router, admin, "bw-global", []string{access.PermissionHostBandwidthManage, access.PermissionClusterRead})
	// 操作人、创建人、远程主机分属三个部门，平台权限应独立于三者的部门归属。
	operatorDepartment := createDepartmentForHTTPTest(t, router, admin, "带宽授权部门")
	createUserForHTTPTest(t, router, admin, "bw-manager", operatorDepartment, []string{manage})
	operator := loginForDepartmentTest(t, router, "bw-manager")
	host := model.Host{
		ID: uuid.NewString(), DepartmentID: createDepartmentForHTTPTest(t, router, admin, "带宽外部部门"),
		Name: "外部部门主机", Address: "192.0.2.21", Mode: model.HostModeSSH, IsActive: true,
		SSHUsername: "internal-user", SSHHostKeyFingerprint: "private-pin", SSHCredentialCiphertext: "private-cipher",
	}
	if err := db.Create(&host).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilitySSH}).Error; err != nil {
		t.Fatal(err)
	}
	// 授权只覆盖带宽相关接口。常规主机目录和详情仍按原来的资源范围判断。
	if r := performJSONRequest(t, router, http.MethodGet, "/api/v1/hosts", nil, operator); r.Code != http.StatusOK || strings.Contains(r.Body.String(), host.ID) {
		t.Fatalf("普通主机列表误公开了其他部门主机 %d", r.Code)
	}
	if r := performJSONRequest(t, router, http.MethodGet, "/api/v1/hosts/"+host.ID, nil, operator); r.Code != http.StatusNotFound {
		t.Fatalf("带宽管理权限不应授予跨部门主机详情访问权 %d", r.Code)
	}
	if r := performJSONRequest(t, router, http.MethodGet, "/api/v1/hosts/"+host.ID+"/bandwidth", nil, operator); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), host.ID) {
		t.Fatalf("旧带宽入口应复用全局带宽权限 %d", r.Code)
	}
	const base = "/api/v1/hosts/bandwidth/pools"
	write := func(cookie *http.Cookie, method, path string, body any, status int) hostmanager.BandwidthPool {
		t.Helper()
		r := performJSONRequest(t, router, method, base+path, body, cookie)
		var out struct {
			Pool hostmanager.BandwidthPool `json:"pool"`
		}
		if r.Code != status || json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Pool.Version == "" || out.Pool.ID == "" {
			t.Fatalf("管理员 %s %s 返回 %d %s", method, path, r.Code, r.Body)
		}
		return out.Pool
	}
	list := func(cookie *http.Cookie) string {
		t.Helper()
		r := performJSONRequest(t, router, http.MethodGet, base, nil, cookie)
		if r.Code != http.StatusOK {
			t.Fatalf("读取带宽池失败 %d %s", r.Code, r.Body)
		}
		return r.Body.String()
	}
	pool := write(admin, http.MethodPost, "", gin.H{"name": "跨部门出口", "total_mbps": 20}, http.StatusCreated)
	if !strings.Contains(list(operator), pool.ID) {
		t.Fatal("获得平台带宽权限的用户应能管理其他人创建的带宽池")
	}
	path := "/" + pool.ID
	change := func(action string, ids ...string) {
		t.Helper()
		pool = write(operator, http.MethodPost, path+"/members", hostmanager.BandwidthMembership{Version: pool.Version, Action: action, HostIDs: ids}, http.StatusOK)
	}
	// 先关联与带宽池不同部门的主机，再加入池所属部门的本机，全程不启用限速。
	change("add", host.ID)
	change("add", model.BuiltinLocalHostID)
	// 上限小于最低值时应在连接主机之前拒绝，原关联与版本保持不变。
	invalid := pool
	invalid.Mode = "dynamic"
	invalid.Members = slices.Clone(pool.Members)
	invalid.Members[0].Priority = true
	invalid.Members[1].MaxMbps, invalid.Members[1].MinKbps = 3, 3001
	if r := performJSONRequest(t, router, http.MethodPut, base+path, invalid, operator); r.Code != http.StatusBadRequest ||
		!strings.Contains(r.Body.String(), hostmanager.ErrBandwidthMinimum.Error()) {
		t.Fatalf("接口应拒绝超过单机上限的最低带宽，返回 %d %s", r.Code, r.Body)
	}
	for _, visible := range []string{list(admin), list(operator)} {
		for _, value := range []string{pool.ID, pool.Name, host.ID, host.Address, model.BuiltinLocalHostID} {
			if !strings.Contains(visible, value) {
				t.Fatal("管理员及获授权用户须能查看全部跨部门成员")
			}
		}
		for _, secret := range []string{host.SSHUsername, host.SSHHostKeyFingerprint, host.SSHCredentialCiphertext} {
			if strings.Contains(visible, secret) {
				t.Fatal("带宽池公开了 SSH 连接信息")
			}
		}
	}
	catalog := performJSONRequest(t, router, http.MethodGet, "/api/v1/hosts/bandwidth", nil, operator)
	var data struct {
		Hosts []hostmanager.BandwidthCandidate `json:"hosts"`
	}
	if catalog.Code != http.StatusOK || json.Unmarshal(catalog.Body.Bytes(), &data) != nil || !slices.ContainsFunc(data.Hosts, func(h hostmanager.BandwidthCandidate) bool {
		return h.ID == host.ID && h.Name == host.Name && h.Address == host.Address && h.Transport == "ssh" && h.PrimaryID == pool.ID
	}) {
		t.Fatalf("带宽主机选择器缺少跨部门成员或归属 %d %s", catalog.Code, catalog.Body)
	}
	if denied := performJSONRequest(t, router, http.MethodGet, base, nil, ordinary); denied.Code != http.StatusForbidden || strings.Contains(denied.Body.String(), host.ID) || strings.Contains(denied.Body.String(), pool.ID) {
		t.Fatal("旧的主机三项权限不能读取带宽池及其成员")
	}
	pool.Name, pool.TotalMbps, pool.Mode = "共享出口", 30, "none"
	if denied := performJSONRequest(t, router, http.MethodPut, base+path, pool, ordinary); denied.Code != http.StatusForbidden {
		t.Fatalf("普通用户越权编辑跨部门带宽池，返回 %d %s", denied.Code, denied.Body)
	}
	pool = write(operator, http.MethodPut, path, pool, http.StatusOK)
	if pool.TotalMbps != 30 || pool.Name != "共享出口" || pool.Mode != "none" || len(pool.Members) != 2 {
		t.Fatal("管理员编辑不限速带宽池后应保留跨部门成员")
	}
	change("remove", host.ID, model.BuiltinLocalHostID)
	var count int64
	if err := db.Model(&model.HostBandwidthBinding{}).Where("primary_id = ?", pool.ID).Count(&count).Error; err != nil || count != 0 || len(pool.Members) != 0 || !strings.Contains(list(operator), pool.ID) {
		t.Fatalf("解绑后应清除全部成员并保留带宽池，剩余 %d 条绑定 %v", count, err)
	}
}

type bandwidthDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *bandwidthDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return errors.New("测试响应期限设置失败")
}

func TestHostBandwidthMembersWriteDeadline(t *testing.T) {
	request := func(body string) *bandwidthDeadlineRecorder {
		w := &bandwidthDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/hosts/bandwidth/pools/pool/members", strings.NewReader(body))
		c.Params = gin.Params{{Key: "id", Value: "pool"}}
		c.Set(currentUserKey, &model.User{})
		// 绑定或设置期限失败时必须在调用主机服务之前返回。
		hostHandler{logger: slog.Default()}.bandwidthPool(c)
		return w
	}
	if w := request(`{"unknown":true}`); w.Code != http.StatusBadRequest || !w.deadline.IsZero() {
		t.Fatal("参数解析失败不应延长响应期限")
	}
	start := time.Now()
	w := request(`{"action":"remove","version":"v1","host_ids":["a"]}`)
	if w.deadline.Before(start.Add(time.Minute)) || w.deadline.After(time.Now().Add(time.Minute)) {
		t.Fatalf("批量调整应单独设置 60 秒响应期限，实际 %v", w.deadline.Sub(start))
	}
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), hostmanager.ErrBandwidthUnavailable.Error()) || strings.Contains(w.Body.String(), "测试响应期限设置失败") {
		t.Fatalf("设置期限失败应返回安全提示，实际 %d %s", w.Code, w.Body)
	}
}

func TestHostBandwidthPoolLifecycle(t *testing.T) {
	router, db := newHostBandwidthTestRouter(t)
	admin := loginForDepartmentTest(t, router, "admin")
	role := createRoleForHTTPTest(t, router, admin, "bw-pool", []string{access.PermissionHostBandwidthManage})
	user := createUserForHTTPTest(t, router, admin, "bandwidth-pool", database.DefaultDepartmentID, []string{role})
	project := createOrdinaryProjectForHTTPTest(t, router, admin, "带宽项目", database.DefaultDepartmentID)
	bindRoleAndProjectForHTTPTest(t, router, admin, user, role, project)
	otherProject := createOrdinaryProjectForHTTPTest(t, router, admin, "其他项目", database.DefaultDepartmentID)
	bindRoleAndProjectForHTTPTest(t, router, admin, user, role, otherProject)
	cookie := loginForDepartmentTest(t, router, "bandwidth-pool")
	testProjectScopes.Store(cookie.Value, project)
	if deployments := performJSONRequest(t, router, http.MethodGet, "/api/v1/deployments", nil, cookie); deployments.Code != http.StatusForbidden {
		t.Fatalf("带宽管理权限不得授予项目部署权限 %d", deployments.Code)
	}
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
	if !strings.Contains(request(http.MethodGet, "?project_id="+otherProject, nil, http.StatusOK), pool.ID) {
		t.Fatal("切换项目后应能读取同一带宽池")
	}
	testProjectScopes.Store(cookie.Value, "invalid-project")
	if !strings.Contains(request(http.MethodGet, "", nil, http.StatusOK), pool.ID) {
		t.Fatal("无效项目头不应影响全局带宽管理")
	}
	testProjectScopes.Store(cookie.Value, project)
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
	pool = change(http.MethodPut, path+"?project_id="+otherProject, pool, http.StatusOK)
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
	if !slices.Equal(statePermissions["host_bandwidth"], []string{access.PermissionHostBandwidthManage}) {
		t.Fatal("带宽变更推送应使用带宽专属权限")
	}
	t.Setenv("EDO_HOST_NETWORK_PREVIEW", "en0=192.0.2.4")
	router, db := newHostBandwidthTestRouter(t)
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
		{"previous", []string{"cluster.read", "cluster.execute", "cluster.update"}, false},
		{"manage", []string{access.PermissionHostBandwidthManage}, true},
	} {
		role := createRoleForHTTPTest(t, router, admin, "bw-"+tc.name, tc.perms)
		name := "bandwidth-" + tc.name
		createUserForHTTPTest(t, router, admin, name, database.DefaultDepartmentID, []string{role})
		cookie := loginForDepartmentTest(t, router, name)
		// 项目上下文失效时也只能依赖平台专属权限，不能影响授权或绕过校验。
		testProjectScopes.Store(cookie.Value, "invalid-project")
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
		if !strings.Contains(list.Body.String(), host.Address) || strings.Contains(r.Body.String(), `"address":`) {
			t.Fatal("主机地址只应由带宽主机选择器返回")
		}
		for _, sensitive := range []string{host.SSHUsername, host.SSHCredentialCiphertext, host.SSHHostKeyFingerprint, "VerifiedAt", "Bytes"} {
			if strings.Contains(list.Body.String(), sensitive) || strings.Contains(r.Body.String(), sensitive) {
				t.Fatal("响应泄露内部信息")
			}
		}
		var body struct {
			Bandwidth hostmanager.BandwidthView `json:"bandwidth"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || body.Bandwidth.PrimaryID != host.ID || body.Bandwidth.Enabled || body.Bandwidth.TotalMbps != 20 || len(body.Bandwidth.Candidates) == 0 {
			t.Fatalf("默认策略错误 %v %s", err, r.Body)
		}
		stale := performJSONRequest(t, router, http.MethodPut, path, map[string]any{"version": "old", "enabled": false}, cookie)
		if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "host_bandwidth_version") {
			t.Fatalf("旧版本写入错误 %d %s", stale.Code, stale.Body)
		}
		if hosts := performJSONRequest(t, router, http.MethodGet, "/api/v1/hosts", nil, cookie); hosts.Code != http.StatusForbidden {
			t.Fatalf("仅有带宽权限不能读取普通主机目录 %d", hosts.Code)
		}
	}
}
