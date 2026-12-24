package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	dnsmanager "edo/internal/dns"
	environmentmanager "edo/internal/environment"
	hostmanager "edo/internal/host"
	"edo/internal/model"
	"edo/internal/projectresource"
	"edo/internal/secret"
)

func TestPlatformInfrastructureAndProjectManagementWithoutProjectMembership(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, current *gorm.DB) {
		db = current
		secrets, err := secret.New(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
		if err != nil {
			t.Fatal(err)
		}
		deps.Hosts = hostmanager.NewService(current, secrets, nil, nil)
		deps.Environments = environmentmanager.NewService(current)
		deps.DNS = dnsmanager.NewService(current, secrets, dnsmanager.NewRegistry())
		deps.ProjectResources = projectresource.New(current, deps.Access, deps.Logger)
	})
	defer cleanup()

	admin := loginForDepartmentTest(t, router, "admin")

	// 构造两个独立部门，各包含项目、主机、环境、集群与域名。
	now := time.Now().UTC()
	deptA := model.Department{ID: uuid.NewString(), Name: "测试部门A", CreatedAt: now, UpdatedAt: now}
	deptB := model.Department{ID: uuid.NewString(), Name: "隔离部门B", CreatedAt: now, UpdatedAt: now}
	for _, dept := range []*model.Department{&deptA, &deptB} {
		if err := db.Create(dept).Error; err != nil {
			t.Fatal(err)
		}
		if err := database.EnsureDepartmentProject(db, dept.ID); err != nil {
			t.Fatal(err)
		}
	}
	projA := model.Project{ID: uuid.NewString(), DepartmentID: deptA.ID, Name: "A部门项目", IsActive: true, CreatedAt: now, UpdatedAt: now}
	projB := model.Project{ID: uuid.NewString(), DepartmentID: deptB.ID, Name: "B部门项目", IsActive: true, CreatedAt: now, UpdatedAt: now}
	for _, project := range []*model.Project{&projA, &projB} {
		if err := db.Create(project).Error; err != nil {
			t.Fatal(err)
		}
	}

	hostA := model.Host{ID: uuid.NewString(), DepartmentID: deptA.ID, ProjectID: projA.ID, Name: "dept-a-host", Mode: model.HostModeSSH, Address: "192.0.2.10", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	hostB := model.Host{ID: uuid.NewString(), DepartmentID: deptB.ID, ProjectID: projB.ID, Name: "dept-b-host", Mode: model.HostModeSSH, Address: "192.0.2.20", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	envA := model.Environment{ID: uuid.NewString(), DepartmentID: deptA.ID, ProjectID: projA.ID, Name: "dept-a-env", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	envB := model.Environment{ID: uuid.NewString(), DepartmentID: deptB.ID, ProjectID: projB.ID, Name: "dept-b-env", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	clusterA := model.KubernetesCluster{ID: uuid.NewString(), DepartmentID: deptA.ID, ProjectID: projA.ID, Name: "dept-a-cluster", Mode: model.KubernetesKubeconfig, APIServer: "https://192.0.2.10:6443", DefaultNamespace: "default", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	clusterB := model.KubernetesCluster{ID: uuid.NewString(), DepartmentID: deptB.ID, ProjectID: projB.ID, Name: "dept-b-cluster", Mode: model.KubernetesKubeconfig, APIServer: "https://192.0.2.20:6443", DefaultNamespace: "default", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	accA := model.DNSProviderAccount{ID: uuid.NewString(), DepartmentID: deptA.ID, ProjectID: projA.ID, Name: "dept-a-dns", Provider: model.DNSProviderCloudflare, PublicConfig: datatypes.JSON(`{}`), SecretCiphertext: "fixture", ConfiguredSecretFields: datatypes.JSON(`[]`), IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	accB := model.DNSProviderAccount{ID: uuid.NewString(), DepartmentID: deptB.ID, ProjectID: projB.ID, Name: "dept-b-dns", Provider: model.DNSProviderCloudflare, PublicConfig: datatypes.JSON(`{}`), SecretCiphertext: "fixture", ConfiguredSecretFields: datatypes.JSON(`[]`), IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	domA := model.DNSDomain{ID: uuid.NewString(), DepartmentID: deptA.ID, ProjectID: projA.ID, AccountID: accA.ID, Name: "a.example.test", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	domB := model.DNSDomain{ID: uuid.NewString(), DepartmentID: deptB.ID, ProjectID: projB.ID, AccountID: accB.ID, Name: "b.example.test", IsActive: true, CreatedBy: "system", CreatedAt: now, UpdatedAt: now}
	for _, record := range []any{&hostA, &hostB, &envA, &envB, &clusterA, &clusterB, &accA, &accB, &domA, &domB} {
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}

	// 创建一个类似「项目开发成员」的角色：同时包含系统、基础设施、项目管理与持续交付权限。
	roleID := createRoleForHTTPTest(t, router, admin, "dev-member-platform-scope", []string{
		access.PermissionSystemRead,
		access.PermissionDNSRead,
		access.PermissionClusterRead,
		"kubernetes.workload.read",
		"project.read",
		access.PermissionProjectResourceRead,
		"application.read",
	})
	userID := createUserForHTTPTest(t, router, admin, "test1-no-project", deptA.ID, []string{roleID})
	// 无普通项目成员关系，默认项目资格动态产生，不依赖实体成员行。
	var memberships int64
	if err := db.Model(&model.ProjectMember{}).Where("user_id = ?", userID).Count(&memberships).Error; err != nil || memberships != 0 {
		t.Fatalf("新用户不应有实体成员行: count=%d err=%v", memberships, err)
	}
	userCookie := loginForDepartmentTest(t, router, "test1-no-project")

	requestWithoutProject := func(method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. /auth/me 不带项目空间头即可返回系统、基础设施、项目管理权限，但不泄露持续交付项目权限。
	meResp := requestWithoutProject(http.MethodGet, "/api/v1/auth/me", userCookie)
	if meResp.Code != http.StatusOK {
		t.Fatalf("/auth/me 失败: status=%d body=%s", meResp.Code, meResp.Body.String())
	}
	var mePayload struct {
		User struct {
			Permissions []string `json:"permissions"`
		} `json:"user"`
	}
	if err := json.Unmarshal(meResp.Body.Bytes(), &mePayload); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		access.PermissionSystemRead,
		access.PermissionDNSRead,
		access.PermissionClusterRead,
		"kubernetes.workload.read",
		"project.read",
		access.PermissionProjectResourceRead,
	} {
		if !slices.Contains(mePayload.User.Permissions, expected) {
			t.Fatalf("无项目成员时缺少平台/基础设施权限 %q: got=%v", expected, mePayload.User.Permissions)
		}
	}
	if slices.Contains(mePayload.User.Permissions, "application.read") {
		t.Fatalf("未加入项目空间不应获得持续交付项目权限: %v", mePayload.User.Permissions)
	}

	// 2. 顶部持续交付项目列表为空；项目管理列表返回本部门项目且隔离外部门项目。
	deliveryProjects := requestWithoutProject(http.MethodGet, "/api/v1/projects", userCookie)
	if deliveryProjects.Code != http.StatusOK || strings.Contains(deliveryProjects.Body.String(), projA.ID) || strings.Contains(deliveryProjects.Body.String(), projB.ID) {
		t.Fatalf("持续交付项目列表不应包含未加入项目: status=%d body=%s", deliveryProjects.Code, deliveryProjects.Body.String())
	}
	managedProjects := requestWithoutProject(http.MethodGet, "/api/v1/projects?scope=manage", userCookie)
	if managedProjects.Code != http.StatusOK || !strings.Contains(managedProjects.Body.String(), projA.ID) || strings.Contains(managedProjects.Body.String(), projB.ID) {
		t.Fatalf("项目管理列表应仅包含本部门项目: status=%d body=%s", managedProjects.Code, managedProjects.Body.String())
	}

	var managed struct {
		Projects []access.ManageableProject `json:"projects"`
	}
	if err := json.Unmarshal(managedProjects.Body.Bytes(), &managed); err != nil {
		t.Fatal(err)
	}
	for _, project := range managed.Projects {
		if project.ID == projA.ID && project.CanViewResources {
			t.Fatal("项目管理目录向未加入项目的部门成员展示了资源入口")
		}
	}

	// 3. 平台基础设施按部门隔离访问。
	for _, tc := range []struct {
		path    string
		include string
		exclude string
	}{
		{"/api/v1/hosts", hostA.ID, hostB.ID},
		{"/api/v1/environments", envA.ID, envB.ID},
		{"/api/v1/kubernetes/clusters", clusterA.ID, clusterB.ID},
		{"/api/v1/dns/domains", domA.ID, domB.ID},
	} {
		resp := requestWithoutProject(http.MethodGet, tc.path, userCookie)
		if resp.Code != http.StatusOK {
			t.Fatalf("无项目成员访问 %s 失败: status=%d body=%s", tc.path, resp.Code, resp.Body.String())
		}
		body := resp.Body.String()
		if !strings.Contains(body, tc.include) {
			t.Fatalf("%s 未返回本部门资源 %s: body=%s", tc.path, tc.include, body)
		}
		if strings.Contains(body, tc.exclude) {
			t.Fatalf("%s 越权返回了其他部门资源 %s: body=%s", tc.path, tc.exclude, body)
		}
	}

	// 4. 查看项目资源必须先进入该项目，同部门管理权限不能替代成员资格。
	for _, id := range []string{projA.ID, projB.ID} {
		path := "/api/v1/projects/" + id + "/resources"
		if resp := requestWithoutProject(http.MethodGet, path, userCookie); resp.Code != http.StatusBadRequest {
			t.Fatalf("项目资源未要求项目上下文: project=%s status=%d", id, resp.Code)
		}
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(userCookie)
		req.Header.Set("X-EDO-Project-ID", id)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("允许读取未加入项目的资源: project=%s status=%d", id, rec.Code)
		}
	}

	// 5. 持续交付业务（如应用列表）在无项目成员时仍严格拦截：无项目头返回 400，带未加入项目头返回 403。
	appsResp := requestWithoutProject(http.MethodGet, "/api/v1/applications", userCookie)
	if appsResp.Code != http.StatusBadRequest {
		t.Fatalf("持续交付接口缺少项目空间头应返回400: status=%d body=%s", appsResp.Code, appsResp.Body.String())
	}
	reqWithUnjoined := httptest.NewRequest(http.MethodGet, "/api/v1/applications", nil)
	reqWithUnjoined.AddCookie(userCookie)
	reqWithUnjoined.Header.Set("X-EDO-Project-ID", projA.ID)
	recWithUnjoined := httptest.NewRecorder()
	router.ServeHTTP(recWithUnjoined, reqWithUnjoined)
	if recWithUnjoined.Code != http.StatusForbidden {
		t.Fatalf("持续交付接口带未加入项目空间头应返回403: status=%d body=%s", recWithUnjoined.Code, recWithUnjoined.Body.String())
	}

	// 6. 超级管理员仍可见全部部门的项目与基础设施。
	for _, tc := range []struct {
		path string
		ids  []string
	}{
		{"/api/v1/projects?scope=manage", []string{projA.ID, projB.ID}},
		{"/api/v1/hosts", []string{hostA.ID, hostB.ID}},
		{"/api/v1/kubernetes/clusters", []string{clusterA.ID, clusterB.ID}},
		{"/api/v1/dns/domains", []string{domA.ID, domB.ID}},
	} {
		resp := requestWithoutProject(http.MethodGet, tc.path, admin)
		if resp.Code != http.StatusOK {
			t.Fatalf("超管访问 %s 失败: status=%d body=%s", tc.path, resp.Code, resp.Body.String())
		}
		body := resp.Body.String()
		for _, id := range tc.ids {
			if !strings.Contains(body, id) {
				t.Fatalf("超管访问 %s 缺少资源 %s: body=%s", tc.path, id, body)
			}
		}
	}
}
