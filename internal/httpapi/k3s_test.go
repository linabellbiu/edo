package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/config"
	"edo/internal/database"
	"edo/internal/hostcredential"
	"edo/internal/k3s"
	"edo/internal/model"
	"edo/internal/secret"
	"edo/internal/sshclient"
)

type k3sHTTPTestTransport struct {
	reads, runs    atomic.Int32
	privilegeCalls atomic.Int32
	privilege      *k3s.HostPrivilege
	statuses       map[string]string
	extraOutput    string
	delay          time.Duration
}

func (transport *k3sHTTPTestTransport) ProbePrivileges(_ context.Context, host model.Host, bundle sshclient.Bundle) (k3s.HostPrivilege, error) {
	transport.privilegeCalls.Add(1)
	if transport.privilege != nil {
		return *transport.privilege, nil
	}
	value := k3s.HostPrivilege{Distribution: "Ubuntu 24.04", Account: "standard", Sudo: "passwordless", SudoEnabled: bundle.UseSudo, Ready: bundle.UseSudo, Message: "当前账号可以免密 sudo。", Guidance: []string{}}
	if host.SSHUsername == "root" {
		value.Account, value.Sudo, value.Ready = "root", "not_needed", true
	} else if !bundle.UseSudo {
		value.Message = "当前账号可以免密使用 sudo，但 EDO 未启用安装提权。"
		value.Guidance = []string{"勾选“使用 sudo 执行 Docker / 安装操作”，测试连接并保存后重新检测。"}
	}
	return value, nil
}

var k3sHTTPPreflightCheckIDs = []string{
	"privilege", "os", "tools", "architecture", "supervisor", "cgroup", "cpu", "memory", "disk", "snapshotter", "overlay_kernel", "cni_kernel", "hostname", "ports", "cni_ports", "download", "system_registry", "endpoint", "swap", "firewall", "selinux", "existing_installation",
}

func (transport *k3sHTTPTestTransport) Read(ctx context.Context, _ model.Host, _ sshclient.Bundle, script string) (string, error) {
	transport.reads.Add(1)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if transport.delay > 0 {
		timer := time.NewTimer(transport.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	if !strings.Contains(script, "EDO_K3S_REPORT_END") {
		return "", errors.New("unexpected non-preflight SSH read")
	}
	var output strings.Builder
	checks := k3sHTTPPreflightCheckIDs
	if strings.Contains(script, "edo_docker_binary=") {
		checks = []string{"privilege", "os", "architecture", "tools", "docker", "runc", "component_images", "bind_address", "ports", "cpu", "memory", "disk", "download", "installation_lock", "hostname"}
	}
	for _, id := range checks {
		status := transport.statuses[id]
		if status == "" {
			status = "passed"
			if id == "system_registry" && strings.Contains(script, "edo_check system_registry warning\n") {
				status = "warning"
			}
			if id == "component_images" {
				status = "warning"
			}
		}
		output.WriteString("EDO_K3S_CHECK\t" + id + "\t" + status + "\n")
	}
	output.WriteString("EDO_K3S_HOSTNAME\tcandidate-node\nEDO_K3S_IDENTITY_BEGIN\naddresses\t192.0.2.241\nmachine_id\t11223344556677889900aabbccddeeff\nsystem_uuid\t\nboot_id\t\nEDO_K3S_IDENTITY_END\nEDO_K3S_REPORT_END\n")
	output.WriteString(transport.extraOutput)
	return output.String(), nil
}

func (transport *k3sHTTPTestTransport) Run(context.Context, model.Host, sshclient.Bundle, string, io.Writer) error {
	transport.runs.Add(1)
	return errors.New("unexpected SSH installation during HTTP test")
}

func TestK3sHTTPFixtureSystemRegistryReflectsProbeSelection(t *testing.T) {
	for _, scenario := range []struct {
		name, script, configured, expected string
	}{
		{name: "默认或继承不冒充已探测", script: "edo_check system_registry warning\n", expected: "warning"},
		{name: "选定仓库返回已探测夹具", script: "edo_registry_status=200\nedo_check system_registry passed\n", expected: "passed"},
		{name: "显式阻断保持失败", script: "edo_check system_registry warning\n", configured: "failed", expected: "failed"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			transport := &k3sHTTPTestTransport{statuses: map[string]string{"system_registry": scenario.configured}}
			output, err := transport.Read(context.Background(), model.Host{}, sshclient.Bundle{}, scenario.script+"EDO_K3S_REPORT_END\n")
			if err != nil || !strings.Contains(output, "EDO_K3S_CHECK\tsystem_registry\t"+scenario.expected+"\n") || transport.runs.Load() != 0 {
				t.Fatalf("系统镜像检查夹具状态不准确：期望 %s，错误 %v", scenario.expected, err)
			}
		})
	}
}

func newK3sHTTPTestRouter(t *testing.T, transports ...k3s.Transport) (*gin.Engine, func()) {
	t.Helper()
	var transport k3s.Transport = &k3sHTTPTestTransport{}
	if len(transports) > 0 {
		transport = transports[0]
	}
	router, cleanup, _ := newK3sHTTPTestRouterAndDB(t, transport)
	return router, cleanup
}

func newK3sHTTPTestRouterAndDB(t *testing.T, transport k3s.Transport) (*gin.Engine, func(), *gorm.DB) {
	t.Helper()
	var fixtureDB *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		fixtureDB = db
		keys, err := secret.New(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
		if err != nil {
			t.Fatal(err)
		}
		credential, err := json.Marshal(sshclient.Bundle{Password: "test-only-ssh-password", UseSudo: true})
		if err != nil {
			t.Fatal(err)
		}
		ciphertext, err := keys.Encrypt(string(credential), hostcredential.AAD("httpapi-deployment-host"))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&model.Host{}).Where("uuid = ?", "httpapi-deployment-host").Updates(map[string]any{
			"ssh_credential_ciphertext": ciphertext,
			"ssh_host_key_fingerprint":  "SHA256:" + strings.Repeat("a", 43),
			"architecture":              model.HostArchitectureAMD64,
		}).Error; err != nil {
			t.Fatal(err)
		}
		deps.K3s = k3s.NewService(db, keys, deps.Kubernetes, deps.Access, config.Runtime{}).WithTransport(transport)
	})
	return router, cleanup, fixtureDB
}

func TestK3sHTTPPreviewQueuesReviewedPlanAndRejectsDuplicate(t *testing.T) {
	transport := &k3sHTTPTestTransport{}
	router, cleanup := newK3sHTTPTestRouter(t, transport)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", map[string]any{
		"action": "create", "profile": "custom", "name": "K3s HTTP plan", "server_host_id": "httpapi-deployment-host",
		"server_options": map[string]any{"datastore-endpoint": "postgres://admin:private-db-password@db.example.invalid/k3s"},
	}, admin)
	if response.Code != http.StatusCreated {
		t.Fatalf("preview: status=%d body=%s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "test-only-ssh-password") || strings.Contains(response.Body.String(), "private-db-password") {
		t.Fatalf("preview leaked a credential: %s", response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("installation preview must not be cached")
	}
	var plan k3s.Plan
	if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil || plan.ID == "" {
		t.Fatalf("invalid plan: %+v %v", plan, err)
	}
	if plan.Preflight != nil || transport.reads.Load() != 0 || transport.privilegeCalls.Load() != 0 || transport.runs.Load() != 0 {
		t.Fatal("原生计划不得检测或安装主机")
	}

	queued := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/installations", map[string]any{"plan_id": plan.ID}, admin)
	if queued.Code != http.StatusAccepted || !strings.Contains(queued.Body.String(), `"status":"pending"`) {
		t.Fatalf("queue: status=%d body=%s", queued.Code, queued.Body.String())
	}
	repeated := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/installations", map[string]any{"plan_id": plan.ID}, admin)
	if repeated.Code != http.StatusConflict || !strings.Contains(repeated.Body.String(), "k3s_plan_consumed") {
		t.Fatalf("duplicate: status=%d body=%s", repeated.Code, repeated.Body.String())
	}
	detail := performJSONRequest(t, router, http.MethodGet, "/api/v1/kubernetes/k3s/installations/"+plan.ID, nil, admin)
	if detail.Code != http.StatusOK || strings.Contains(detail.Body.String(), "private-db-password") {
		t.Fatalf("detail: status=%d body=%s", detail.Code, detail.Body.String())
	}
}

func TestK3sHTTPJoinOptionsAndPreviewUseTargetVersionAndRejectUpgrade(t *testing.T) {
	var version atomic.Value
	var clusterWrites atomic.Int32
	version.Store("v1.35.5+k3s1")
	clusterAPI := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			clusterWrites.Add(1)
			http.Error(w, "unexpected API mutation during preview", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/readyz":
			_, _ = io.WriteString(w, "ok")
			return
		case "/api/v1/nodes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"NodeList","items":[{"metadata":{"name":"existing-server","uid":"existing-server"},"status":{"nodeInfo":{"machineID":"fedcba9876543210fedcba9876543210"},"addresses":[{"type":"InternalIP","address":"192.0.2.10"}],"conditions":[{"type":"Ready","status":"True"}]}}]}`)
			return
		case "/version":
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"gitVersion": version.Load().(string)})
	}))
	defer clusterAPI.Close()
	router, cleanup := newK3sHTTPTestRouter(t)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	defaultOptions := performJSONRequest(t, router, http.MethodGet, "/api/v1/kubernetes/k3s/options", nil, admin)
	var catalog k3s.Catalog
	if defaultOptions.Code != http.StatusOK || json.Unmarshal(defaultOptions.Body.Bytes(), &catalog) != nil || catalog.Version != k3s.CatalogK3sVersion || catalog.DefaultVersion != catalog.Version || catalog.TargetVersion != "" {
		t.Fatalf("create default must retain the schema version: %d %s", defaultOptions.Code, defaultOptions.Body.String())
	}
	created := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/clusters", map[string]any{
		"name": "target-version-http", "mode": "kubeconfig", "default_namespace": "default", "kubeconfig": kubeconfigForHTTPTest(clusterAPI),
	}, admin)
	var cluster struct {
		Cluster struct {
			ID string `json:"id"`
		} `json:"cluster"`
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &cluster) != nil || cluster.Cluster.ID == "" {
		t.Fatalf("create fixture cluster: %d %s", created.Code, created.Body.String())
	}
	options := performJSONRequest(t, router, http.MethodGet, "/api/v1/kubernetes/k3s/options?cluster_id="+cluster.Cluster.ID, nil, admin)
	if options.Code != http.StatusOK || json.Unmarshal(options.Body.Bytes(), &catalog) != nil || catalog.Version != k3s.CatalogK3sVersion || catalog.DefaultVersion != "v1.35.5+k3s1" || catalog.TargetVersion != catalog.DefaultVersion {
		t.Fatalf("join defaults must use the live target version: %d %s", options.Code, options.Body.String())
	}
	request := map[string]any{
		"action": "join", "profile": "default", "cluster_id": cluster.Cluster.ID, "agent_host_ids": []string{"httpapi-deployment-host"}, "endpoint": "https://192.0.2.10:6443",
		"installer": map[string]any{"version": k3s.CatalogK3sVersion},
	}
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", request, admin)
	var plan k3s.Plan
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &plan) != nil || plan.Version != "v1.35.5+k3s1" || plan.TargetVersion != plan.Version {
		t.Fatalf("join preview: %d %s", response.Code, response.Body.String())
	}
	version.Store("v1.35.6+k3s1")
	executed := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/installations", map[string]any{"plan_id": plan.ID}, admin)
	if executed.Code != http.StatusConflict || !strings.Contains(executed.Body.String(), `"code":"k3s_target_version_changed"`) {
		t.Fatalf("upgraded target must require another review: %d %s", executed.Code, executed.Body.String())
	}
	request["profile"] = "custom"
	request["installer"] = map[string]any{"version": k3s.CatalogK3sVersion}
	rejected := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", request, admin)
	if rejected.Code != http.StatusBadRequest || !strings.Contains(rejected.Body.String(), `"code":"invalid_k3s_config"`) {
		t.Fatalf("newer agents must fail during preview: %d %s", rejected.Code, rejected.Body.String())
	}
	request["installer"] = map[string]any{}
	fresh := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", request, admin)
	if fresh.Code != http.StatusCreated || json.Unmarshal(fresh.Body.Bytes(), &plan) != nil || plan.Version != "v1.35.6+k3s1" {
		t.Fatalf("custom without version must follow target: %d %s", fresh.Code, fresh.Body.String())
	}
	queued := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/installations", map[string]any{"plan_id": plan.ID}, admin)
	if queued.Code != http.StatusAccepted {
		t.Fatalf("live version check must not deadlock inside the database transaction: %d %s", queued.Code, queued.Body.String())
	}
	missing := performJSONRequest(t, router, http.MethodGet, "/api/v1/kubernetes/k3s/options?cluster_id=missing-cluster", nil, admin)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("scoped target lookup must reject an unknown cluster: %d %s", missing.Code, missing.Body.String())
	}
	if clusterWrites.Load() != 0 {
		t.Fatal("target preflight must not mint tokens or mutate cluster resources")
	}
}

func TestK3sHTTPJoinOptionsRequireNodeInstallationPermission(t *testing.T) {
	router, cleanup := newK3sHTTPTestRouter(t)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	role := createRoleForHTTPTest(t, router, admin, "k3s-create-options-only", []string{access.PermissionClusterCreate, access.PermissionClusterExecute, access.PermissionClusterUpdate, access.PermissionClusterRead})
	createUserForHTTPTest(t, router, admin, "k3s-options-user", "", []string{role})
	reader := loginForDepartmentTest(t, router, "k3s-options-user")
	response := performJSONRequest(t, router, http.MethodGet, "/api/v1/kubernetes/k3s/options?cluster_id=private-target", nil, reader)
	if response.Code != http.StatusForbidden {
		t.Fatalf("create permission must not authorize probing a join target: %d %s", response.Code, response.Body.String())
	}
}

func TestK3sHTTPInstallRequiresExecuteAndAssociationPermissions(t *testing.T) {
	transport := &k3sHTTPTestTransport{}
	router, cleanup := newK3sHTTPTestRouter(t, transport)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	role := createRoleForHTTPTest(t, router, admin, "k3s-create-only", []string{access.PermissionClusterCreate})
	createUserForHTTPTest(t, router, admin, "k3s-create-only", "", []string{role})
	reader := loginForDepartmentTest(t, router, "k3s-create-only")
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", map[string]any{
		"action": "create", "profile": "default", "name": "K3s forbidden", "server_host_id": "httpapi-deployment-host",
	}, reader)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "permission_denied") {
		t.Fatalf("creation permission must not grant SSH installation: status=%d body=%s", response.Code, response.Body.String())
	}
	if transport.reads.Load() != 0 || transport.runs.Load() != 0 {
		t.Fatal("unauthorized request executed SSH before checking installation permissions")
	}
}

func TestK3sHTTPPlanAndLogsAreRestrictedToTheirOwner(t *testing.T) {
	router, cleanup := newK3sHTTPTestRouter(t)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", map[string]any{
		"action": "create", "profile": "default", "name": "K3s owner", "server_host_id": "httpapi-deployment-host",
	}, admin)
	var plan k3s.Plan
	if err := json.Unmarshal(response.Body.Bytes(), &plan); response.Code != http.StatusCreated || err != nil || plan.ID == "" {
		t.Fatalf("preview: status=%d body=%s err=%v", response.Code, response.Body.String(), err)
	}
	role := createRoleForHTTPTest(t, router, admin, "k3s-another-owner", []string{access.PermissionClusterRead, access.PermissionClusterCreate, access.PermissionClusterUpdate, access.PermissionClusterExecute})
	createUserForHTTPTest(t, router, admin, "k3s-another-owner", "", []string{role})
	other := loginForDepartmentTest(t, router, "k3s-another-owner")
	for _, request := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/kubernetes/k3s/installations/" + plan.ID, nil},
		{http.MethodPost, "/api/v1/kubernetes/k3s/installations", map[string]any{"plan_id": plan.ID}},
	} {
		result := performJSONRequest(t, router, request.method, request.path, request.body, other)
		if result.Code != http.StatusNotFound {
			t.Fatalf("another user's installation must not be visible: status=%d body=%s", result.Code, result.Body.String())
		}
	}
}

func k3sHTTPPreflightState(t *testing.T, db *gorm.DB) map[string]int64 {
	t.Helper()
	counts := map[string]int64{}
	for _, resource := range []struct {
		name  string
		model any
	}{
		{"plans", &model.K3sInstallation{}},
		{"host-locks", &model.K3sInstallationHostLock{}},
		{"jobs", &model.Job{}},
		{"outbox", &model.OutboxEvent{}},
	} {
		var count int64
		if err := db.Model(resource.model).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		counts[resource.name] = count
	}
	return counts
}

func TestK3sHTTPIndependentFailedPreflightReturnsCompleteReportWithoutCreatingPlanOrTask(t *testing.T) {
	transport := &k3sHTTPTestTransport{
		statuses:    map[string]string{"memory": "failed", "ports": "failed", "snapshotter": "failed", "existing_installation": "failed"},
		extraOutput: "EDO_PRIVATE_OUTPUT\tprivate-remote-diagnostic password=private-remote-password\n",
	}
	router, cleanup, db := newK3sHTTPTestRouterAndDB(t, transport)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	before := k3sHTTPPreflightState(t, db)
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/preflight", map[string]any{
		"action": "create", "profile": "default", "name": "K3s blocked preflight", "server_host_id": "httpapi-deployment-host",
	}, admin)
	var report k3s.PreflightReport
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &report) != nil {
		t.Fatalf("独立诊断响应无效: status=%d body=%s", response.Code, response.Body.String())
	}
	failure := struct{ Preflight *k3s.PreflightReport }{&report}

	if failure.Preflight == nil || failure.Preflight.Passed || failure.Preflight.CheckedAt.IsZero() || len(failure.Preflight.Hosts) != 1 || failure.Preflight.Hosts[0].Passed || failure.Preflight.Hosts[0].Role != "server" {
		t.Fatalf("failed master preflight is incomplete: %+v", failure.Preflight)
	}
	checks := map[string]k3s.PreflightCheck{}
	for _, check := range failure.Preflight.Hosts[0].Checks {
		checks[check.ID] = check
	}
	for _, id := range k3sHTTPPreflightCheckIDs {
		check, exists := checks[id]
		want := "passed"
		if id == "system_registry" {
			want = "warning"
		}
		if status := transport.statuses[id]; status != "" {
			want = status
		}
		if !exists || check.Status != want || check.Name == "" || check.Message == "" {
			t.Fatalf("preflight failure omitted check %s or hid its result: %+v", id, checks)
		}
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("failed preflight report must not be cached")
	}
	for _, private := range []string{"private-remote-diagnostic", "private-remote-password", "test-only-ssh-password", "11223344556677889900aabbccddeeff", "192.0.2.241"} {
		if strings.Contains(response.Body.String(), private) {
			t.Fatalf("failed report exposed private remote data: %s", response.Body.String())
		}
	}
	if transport.reads.Load() != 1 || transport.runs.Load() != 0 {
		t.Fatalf("preview did not remain read-only: reads=%d runs=%d", transport.reads.Load(), transport.runs.Load())
	}
	for name, count := range k3sHTTPPreflightState(t, db) {
		if count != before[name] {
			t.Fatalf("failed preflight created %s: before=%d after=%d", name, before[name], count)
		}
	}
}

func TestK3sHTTPCrossDepartmentPreflightRejectsHostBeforeSSH(t *testing.T) {
	transport := &k3sHTTPTestTransport{}
	router, cleanup, db := newK3sHTTPTestRouterAndDB(t, transport)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	departmentID := createDepartmentForHTTPTest(t, router, admin, "K3s 其他部门")
	actor := k3sDepartmentManagerForTest(t, router, admin, "kubernetes.node.create")
	other := model.Project{ID: "k3s-other-project", DepartmentID: departmentID, Name: "Other K3s project", IsActive: true}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.Host{}).Where("uuid = ?", "httpapi-deployment-host").Updates(map[string]any{"project_id": other.ID, "department_id": departmentID}).Error; err != nil {
		t.Fatal(err)
	}
	before := k3sHTTPPreflightState(t, db)
	response := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", map[string]any{
		"action": "create", "profile": "default", "name": "K3s cross-department preflight", "server_host_id": "httpapi-deployment-host",
	}, actor)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"k3s_host_changed"`) {
		t.Fatalf("cross-department host was not rejected by the saved host scope: %d %s", response.Code, response.Body.String())
	}
	if transport.reads.Load() != 0 || transport.runs.Load() != 0 || transport.privilegeCalls.Load() != 0 {
		t.Fatal("cross-department host was probed by SSH before checking department scope")
	}
	for name, count := range k3sHTTPPreflightState(t, db) {
		if count != before[name] {
			t.Fatalf("cross-department request created %s", name)
		}
	}
}

func TestK3sHTTPNativePlanDoesNotWaitForHostDiagnostics(t *testing.T) {
	transport := &k3sHTTPTestTransport{delay: 100 * time.Millisecond}
	router, cleanup := newK3sHTTPTestRouter(t, transport)
	defer cleanup()
	admin := loginForDepartmentTest(t, router, "admin")
	server := httptest.NewUnstartedServer(router)
	server.Config.WriteTimeout = 50 * time.Millisecond
	server.Start()
	defer server.Close()
	payload, err := json.Marshal(map[string]any{
		"action": "create", "profile": "default", "name": "K3s real HTTP deadline", "server_host_id": "httpapi-deployment-host",
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/kubernetes/k3s/plans", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-EDO-Project-ID", database.DefaultProjectID(database.DefaultDepartmentID))
	request.AddCookie(admin)
	client := server.Client()
	client.Timeout = 5 * time.Second
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("real HTTP connection expired before read-only preflight completed: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("preflight response was truncated by the server write deadline: %v", err)
	}
	var plan k3s.Plan
	if response.StatusCode != http.StatusCreated || json.Unmarshal(body, &plan) != nil || plan.ID == "" || plan.Preflight != nil {
		t.Fatalf("原生计划应独立于主机检测: status=%d body=%s", response.StatusCode, body)
	}
	if transport.reads.Load() != 0 || transport.privilegeCalls.Load() != 0 || transport.runs.Load() != 0 {
		t.Fatal("原生计划不应等待任何 SSH 诊断")
	}

	if response.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("real HTTP preflight response must not be cached")
	}
}

func TestK3sHTTPIndependentSudoDiagnosticDoesNotGateNativePlan(t *testing.T) {
	for _, scenario := range []struct {
		name, username string
		sudo           bool
		allowed        bool
	}{
		{name: "非root未启用sudo", username: "ubuntu"},
		{name: "root无需sudo", username: "root", allowed: true},
		{name: "非root显式启用sudo", username: "ubuntu", sudo: true, allowed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			transport := &k3sHTTPTestTransport{}
			router, cleanup, db := newK3sHTTPTestRouterAndDB(t, transport)
			defer cleanup()
			admin := loginForDepartmentTest(t, router, "admin")
			keys, err := secret.New(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
			if err != nil {
				t.Fatal(err)
			}
			credential, err := json.Marshal(sshclient.Bundle{Password: "private-sudo-check-password", UseSudo: scenario.sudo})
			if err != nil {
				t.Fatal(err)
			}
			ciphertext, err := keys.Encrypt(string(credential), hostcredential.AAD("httpapi-deployment-host"))
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&model.Host{}).Where("uuid = ?", "httpapi-deployment-host").Updates(map[string]any{
				"name": "sudo-check-host", "ssh_username": scenario.username, "ssh_credential_ciphertext": ciphertext,
			}).Error; err != nil {
				t.Fatal(err)
			}
			before := k3sHTTPPreflightState(t, db)
			for _, path := range []string{"/api/v1/kubernetes/k3s/preflight"} {
				input := map[string]any{"action": "create", "mode": "native", "profile": "default", "name": "提权检测", "server_host_id": "httpapi-deployment-host", "datastore": "etcd"}
				response := performJSONRequest(t, router, http.MethodPost, path, input, admin)
				if scenario.allowed {
					expected := http.StatusOK
					if strings.HasSuffix(path, "/plans") {
						expected = http.StatusCreated
					}
					if response.Code != expected || transport.reads.Load() == 0 || transport.runs.Load() != 0 {
						t.Fatalf("已满足提权条件仍被阻断或执行安装: %d %s", response.Code, response.Body.String())
					}
					continue
				}
				var report k3s.PreflightReport
				if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &report) != nil {
					t.Fatalf("未返回权限检测报告: %d %s", response.Code, response.Body.String())
				}

				if report.Passed || len(report.Hosts) != 1 || report.Hosts[0].Privilege == nil || report.Hosts[0].Privilege.Ready || !strings.Contains(strings.Join(report.Hosts[0].Privilege.Guidance, " "), "使用 sudo 执行 Docker / 安装操作") {
					t.Fatal("缺少准确权限状态及修复引导")
				}
				if strings.Contains(response.Body.String(), "private-sudo-check-password") || transport.reads.Load() != 0 || transport.runs.Load() != 0 || transport.privilegeCalls.Load() == 0 {
					t.Fatal("权限未就绪仍执行完整检测或泄露凭据")
				}
				for name, count := range k3sHTTPPreflightState(t, db) {
					if count != before[name] {
						t.Fatalf("失败检测创建了 %s", name)
					}
				}
			}
			reads, privileges := transport.reads.Load(), transport.privilegeCalls.Load()
			planned := performJSONRequest(t, router, http.MethodPost, "/api/v1/kubernetes/k3s/plans", map[string]any{"action": "create", "mode": "native", "profile": "default", "name": "直接调用官方脚本", "server_host_id": "httpapi-deployment-host"}, admin)
			var plan k3s.Plan
			if planned.Code != http.StatusCreated || json.Unmarshal(planned.Body.Bytes(), &plan) != nil || plan.Preflight != nil || plan.ID == "" {
				t.Fatalf("原生计划仍受 sudo 诊断限制: %d %s", planned.Code, planned.Body.String())
			}
			if transport.reads.Load() != reads || transport.privilegeCalls.Load() != privileges || transport.runs.Load() != 0 || strings.Contains(planned.Body.String(), "private-sudo-check-password") {
				t.Fatal("生成计划执行了额外检测或泄露凭据")
			}
			for name, count := range k3sHTTPPreflightState(t, db) {
				expected := before[name]
				if name == "plans" {
					expected++
				}
				if count != expected {
					t.Fatalf("生成计划意外修改 %s", name)
				}
			}

			var saved model.Host
			if err := db.First(&saved, "uuid = ?", "httpapi-deployment-host").Error; err != nil || saved.SSHCredentialCiphertext != ciphertext {
				t.Fatal("检测或计划修改了原凭据")
			}
		})
	}
}

func k3sDepartmentManagerForTest(t *testing.T, router http.Handler, admin *http.Cookie, extra ...string) *http.Cookie {
	t.Helper()
	role := createRoleForHTTPTest(t, router, admin, "department-k3s-manager", append([]string{
		access.PermissionClusterRead, access.PermissionClusterCreate, access.PermissionClusterUpdate, access.PermissionClusterExecute,
	}, extra...))
	createUserForHTTPTest(t, router, admin, "department-k3s-manager", "", []string{role})
	return loginForDepartmentTest(t, router, "department-k3s-manager")
}

func TestK3sHTTPDepartmentManagementSharesHostsAcrossProjects(t *testing.T) {
	for _, mode := range []string{"native-plan", "native-without-node-permission", "k3d-plan", "standalone-check"} {
		t.Run(mode, func(t *testing.T) {
			transport := &k3sHTTPTestTransport{}
			router, cleanup, db := newK3sHTTPTestRouterAndDB(t, transport)
			defer cleanup()
			admin := loginForDepartmentTest(t, router, "admin")
			var extra []string
			if mode == "native-plan" {
				extra = []string{"kubernetes.node.create"}
			}
			actor := k3sDepartmentManagerForTest(t, router, admin, extra...)
			other := model.Project{ID: "shared-host-source-project", DepartmentID: database.DefaultDepartmentID, Name: "同部门来源项目", IsActive: true}
			if err := db.Create(&other).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&model.Host{}).Where("uuid = ?", "httpapi-deployment-host").Update("project_id", other.ID).Error; err != nil {
				t.Fatal(err)
			}
			input := k3dHTTPInput("同部门管理")
			path, want := "/api/v1/kubernetes/k3s/plans", http.StatusCreated
			if strings.HasPrefix(mode, "native") {
				input = map[string]any{"action": "create", "profile": "default", "name": "同部门原生安装", "server_host_id": "httpapi-deployment-host"}
			}
			if mode == "standalone-check" {
				path, want = "/api/v1/kubernetes/k3s/preflight", http.StatusOK
			}
			response := performJSONRequest(t, router, http.MethodPost, path, input, actor)
			if mode == "native-without-node-permission" {
				if response.Code != http.StatusForbidden || transport.reads.Load() != 0 || transport.runs.Load() != 0 || transport.privilegeCalls.Load() != 0 {
					t.Fatalf("缺少节点创建权限必须在远程调用前拒绝: status=%d body=%s", response.Code, response.Body.String())
				}
				var count int64
				if err := db.Model(&model.K3sInstallation{}).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("无权限原生请求不应保存计划: count=%d err=%v", count, err)
				}
				return
			}
			if response.Code != want || transport.runs.Load() != 0 {
				t.Fatalf("部门管理不能依赖来源项目成员或部署 use 授权: status=%d body=%s", response.Code, response.Body.String())
			}
			if mode != "native-plan" && transport.reads.Load() == 0 {
				t.Fatal("共享主机没有执行真实只读夹具检测")
			}
			var saved model.Host
			if err := db.First(&saved, "uuid = ?", "httpapi-deployment-host").Error; err != nil || saved.ProjectID != other.ID || saved.DepartmentID != other.DepartmentID {
				t.Fatalf("共享管理改写主机归属: %+v err=%v", saved, err)
			}
		})
	}
}
