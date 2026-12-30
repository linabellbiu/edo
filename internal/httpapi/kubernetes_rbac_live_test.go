//go:build k3d_integration

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	authv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/kube"
	"edo/internal/terminal"
)

const (
	liveBlue = "edo-blue"
	liveGold = "edo-gold"
)

// 仅接收独立、显式提供的本机 k3d 配置，不加载默认上下文或外部凭据。
func liveK3dConfig(t *testing.T) ([]byte, *rest.Config) {
	t.Helper()
	raw, err := os.ReadFile(os.Getenv("EDO_TEST_K3D_KUBECONFIG"))
	if err != nil {
		t.Fatal("请指定本轮专用的 EDO_TEST_K3D_KUBECONFIG")
	}
	config, err := clientcmd.Load(raw)
	if err != nil || !strings.HasPrefix(config.CurrentContext, "k3d-edo-rbac-") || len(config.Clusters) != 1 || len(config.AuthInfos) != 1 {
		t.Fatal("需要独立的 k3d-edo-rbac-* 集群")
	}
	for _, c := range config.Clusters {
		if c == nil || c.ProxyURL != "" || c.InsecureSkipTLSVerify || c.CertificateAuthority != "" || len(c.CertificateAuthorityData) == 0 {
			t.Fatal("只接受本地回环接口和内嵌 CA")
		}
		endpoint, err := url.Parse(c.Server)
		if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() != "127.0.0.1" || endpoint.User != nil || endpoint.Port() == "" {
			t.Fatal("专用 API 必须监听本机回环地址")
		}
	}
	for _, u := range config.AuthInfos {
		if u == nil || u.Exec != nil || u.AuthProvider != nil || u.ClientKey != "" || u.ClientCertificate != "" || u.TokenFile != "" || u.Impersonate != "" || len(u.ClientKeyData) == 0 {
			t.Fatal("仅使用内嵌的测试客户端证书")
		}
	}
	cfg, err := clientcmd.RESTConfigFromKubeConfig(raw)
	if err != nil {
		t.Fatal("解析专用 kubeconfig 失败")
	}
	cfg.Timeout = 5 * time.Second
	return raw, cfg
}

func liveK3dClient(t *testing.T, cfg *rest.Config, principal string) *kubernetes.Clientset {
	t.Helper()
	c := rest.CopyConfig(cfg)
	c.Impersonate.UserName = principal
	client, err := kubernetes.NewForConfig(c)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestK3dRBACLifecycle(t *testing.T) {
	ctx := t.Context()
	raw, cfg := liveK3dConfig(t)
	native := liveK3dClient(t, cfg, "")
	get := metav1.GetOptions{}
	version, err := native.Discovery().ServerVersion()
	if err != nil || !strings.Contains(version.GitVersion, "+k3s") {
		t.Fatalf("无法确认 K3s 版本: %v", err)
	}
	t.Log("K3s", version.GitVersion)
	for _, ns := range []string{liveBlue, liveGold} {
		space, err := native.CoreV1().Namespaces().Get(ctx, ns, get)
		if err != nil || space.Labels["edo.dev/rbac-test"] != "true" {
			t.Fatalf("命名空间 %s 未标为验收专用: %v", ns, err)
		}
	}
	var service *kube.Service
	router, cleanup := newAuthTestRouter(t, func(d *Dependencies, _ *gorm.DB) {
		service = d.Kubernetes
		service.ConfigureInventoryMonitoring()
		d.Terminal = terminal.NewService(d.Docker, d.Kubernetes, 5*time.Minute)
	})
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	const read = "kubernetes.workload.read"
	const execute = "kubernetes.workload.execute"
	base := []string{access.PermissionClusterRead, access.PermissionTerminalOpen, read}
	full := append(base, execute)
	role := createRoleForHTTPTest(t, router, admin, "k3d-operator", full)
	uid := createUserForHTTPTest(t, router, admin, "k3d-member", "", []string{role})
	// 管理员在默认项目接入基础设施，普通成员使用同部门的业务项目。
	project := createOrdinaryProjectForHTTPTest(t, router, admin, "k3d-delivery", database.DefaultDepartmentID)
	bindRoleAndProjectForHTTPTest(t, router, admin, uid, role, project)
	user := loginForDepartmentTest(t, router, "k3d-member")
	testProjectScopes.Store(user.Value, project)
	t.Cleanup(func() {
		testProjectScopes.Delete(user.Value)
		testProjectScopes.Delete(admin.Value)
	})
	memberCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{
		UserID: uid, ProjectID: project, DepartmentID: database.DefaultDepartmentID,
	})
	const clusters = "/api/v1/kubernetes/clusters"
	added := performJSONRequest(t, router, http.MethodPost, clusters, map[string]any{"name": "k3d-live", "mode": "kubeconfig", "default_namespace": liveBlue, "kubeconfig": string(raw)}, admin)
	var registration struct{ Cluster struct{ ID string } }
	if added.Code != 201 || json.Unmarshal(added.Body.Bytes(), &registration) != nil || registration.Cluster.ID == "" {
		t.Fatalf("接入专用集群失败 HTTP %d", added.Code)
	}
	id := registration.Cluster.ID
	testProjectScopes.Store(admin.Value, project)
	path := clusters + "/" + id
	selector := metav1.ListOptions{LabelSelector: "edo.dev/managed-by=edo-rbac,edo.dev/cluster=" + id}
	state := kube.RBACState{}
	policy := func(method, endpoint string, data map[string]any) {
		t.Helper()
		data["expected_revision"] = state.Revision
		res := performJSONRequest(t, router, method, path+"/rbac/"+endpoint, data, admin)
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &state) != nil || state.Status == "error" {
			t.Fatalf("%s %s HTTP %d %s %s", method, endpoint, res.Code, state.Status, state.LastError)
		}
	}
	for _, grant := range []struct {
		ns    string
		codes []string
	}{{liveBlue, []string{read}}, {liveGold, []string{read, execute}}} {
		preview := performJSONRequest(t, router, http.MethodPost, path+"/rbac/grants/preview", kube.RBACGrantInput{
			RoleID: role, Namespace: grant.ns, Permissions: grant.codes, ExpectedRevision: state.Revision,
		}, admin)
		var plan kube.RBACPreview
		if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &plan) != nil || plan.AffectedUsers != 1 {
			t.Fatalf("预览未命中同部门普通成员 HTTP %d，命中 %d 人", preview.Code, plan.AffectedUsers)
		}
		policy(http.MethodPost, "grants", map[string]any{"namespace": grant.ns, "role_id": role, "permissions": grant.codes})
	}
	policy(http.MethodPut, "mode", map[string]any{"enabled": true})
	t.Cleanup(func() {
		if state.Enabled {
			policy(http.MethodPut, "mode", map[string]any{"enabled": false})
			policy(http.MethodPost, "sync", map[string]any{})
		}
	})
	policy(http.MethodPost, "sync", map[string]any{})
	if state.Status != "synced" || !state.Enabled {
		t.Fatalf("映射未启用: %s", state.Status)
	}
	rbac := native.RbacV1()
	bindings := func() []rbacv1.RoleBinding {
		t.Helper()
		list, err := rbac.RoleBindings("").List(ctx, selector)
		if err != nil {
			t.Fatal(err)
		}
		return list.Items
	}
	identity := func(old string) string {
		t.Helper()
		var items []rbacv1.RoleBinding
		for deadline := time.Now().Add(18 * time.Second); ; {
			items = bindings()
			if len(items) == 2 && len(items[0].Subjects) == 1 && len(items[1].Subjects) == 1 && items[0].Subjects[0].Name == items[1].Subjects[0].Name && items[0].Subjects[0].Name != old {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("未同步两个命名空间的新身份，当前绑定数 %d", len(items))
			}
			time.Sleep(300 * time.Millisecond)
		}
		for _, item := range items {
			subject := item.Subjects[0]
			if subject.Kind != "User" || !strings.HasPrefix(subject.Name, "edo:") || !strings.Contains(subject.Name, ":"+uid+":") || item.RoleRef.Kind != "Role" {
				t.Fatal("绑定主体或引用角色不符")
			}
			if _, err := rbac.Roles(item.Namespace).Get(ctx, item.RoleRef.Name, get); err != nil {
				t.Fatal(err)
			}
		}
		if items[0].Namespace == items[1].Namespace {
			t.Fatal("两个角色绑定落在了同一个命名空间")
		}
		return items[0].Subjects[0].Name
	}
	if n := len(bindings()); n != 2 {
		t.Fatalf("预览命中同部门成员，手动同步状态 %s，实际生成 %d 个 RoleBinding，预期 2 个", state.Status, n)
	}
	first := identity("")
	t.Log("同步成功，两个命名空间分别生成 Role 和 RoleBinding，主体匹配普通成员")
	bg, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() { _ = service.RunInventoryMonitoring(bg, nil) })
	t.Cleanup(func() { cancel(); workers.Wait() })
	podRead := func(ns string, want int) string {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; {
			res := performJSONRequest(t, router, http.MethodGet, path+"/resources/pods/demo?namespace="+ns, nil, user)
			if res.Code == 503 && res.Header().Get("X-EDO-Snapshot-State") == "pending" && time.Now().Before(deadline) {
				time.Sleep(300 * time.Millisecond)
				continue
			}
			if res.Code != want {
				t.Fatalf("读取 %s/demo HTTP %d，预期 %d", ns, res.Code, want)
			}
			if want != 200 {
				return ""
			}
			pod, err := native.CoreV1().Pods(ns).Get(ctx, "demo", get)
			if err != nil || pod.Labels["edo.dev/rbac-test"] != "true" || !strings.Contains(res.Body.String(), string(pod.UID)) {
				t.Fatalf("Pod UID 不符 %s: %v", ns, err)
			}
			return string(pod.UID)
		}
	}
	scale := func(principal, ns string, want int) {
		t.Helper()
		review, err := liveK3dClient(t, cfg, principal).AuthorizationV1().SelfSubjectAccessReviews().Create(ctx,
			&authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authv1.ResourceAttributes{
					Namespace: ns, Group: "apps", Resource: "deployments", Subresource: "scale", Name: "server", Verb: "update",
				},
			}}, metav1.CreateOptions{})
		if err != nil || review.Status.EvaluationError != "" || review.Status.Allowed != (want == 200) {
			t.Fatalf("K3s 原生缩放权限与预期不符 %s: %v", ns, err)
		}
		deployments := native.AppsV1().Deployments(ns)
		before, err := deployments.Get(ctx, "server", get)
		if err != nil {
			t.Fatal(err)
		}
		if before.Labels["edo.dev/rbac-test"] != "true" || before.Spec.Replicas == nil || (*before.Spec.Replicas != 1 && *before.Spec.Replicas != 2) {
			t.Fatalf("拒绝缩放非预期的测试工作负载 %s/server", ns)
		}
		original := *before.Spec.Replicas
		target := int32(2)
		if original == 2 {
			target = 1
		}
		res := performJSONRequest(t, router, http.MethodPost, path+"/resources/deployments/server/actions?namespace="+ns, map[string]any{"action": "scale", "replicas": target, "uid": before.UID, "resource_version": before.ResourceVersion}, user)
		if res.Code != want {
			t.Fatalf("缩放 %s HTTP %d，预期 %d: %s", ns, res.Code, want, res.Body.String())
		}
		after, err := deployments.Get(ctx, "server", get)
		if want != 200 {
			target = original
		}
		if err != nil || *after.Spec.Replicas != target || before.UID != after.UID {
			t.Fatalf("%s 实际副本数或对象身份不符: %v", ns, err)
		}
		t.Logf("%s 缩放 HTTP %d，实际副本 %d → %d", ns, res.Code, original, target)
	}
	podRead(liveBlue, 200)
	podRead(liveGold, 200)
	if _, err := service.GetResource(memberCtx, id, "pods", liveBlue, "demo", false); err != nil {
		t.Fatalf("原生授权撤销前业务项目读取失败: %v", err)
	}
	scale(first, liveBlue, 403)
	scale(first, liveGold, 200)
	// 仅移除本次生成的一个原生绑定的主体，EDO 角色与授权保持原样。
	var blue rbacv1.RoleBinding
	for _, b := range bindings() {
		if b.Namespace == liveBlue {
			blue = b
		}
	}
	if len(blue.Subjects) != 1 || blue.Subjects[0].Name != first {
		t.Fatal("没有本次测试的蓝色命名空间绑定")
	}
	original := blue.Subjects
	blue.Subjects = nil
	changed, err := rbac.RoleBindings(liveBlue).Update(ctx, &blue, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	denied := func(principal, ns string) {
		t.Helper()
		client := liveK3dClient(t, cfg, principal)
		for deadline := time.Now().Add(5 * time.Second); ; {
			_, err := client.CoreV1().Pods(ns).Get(ctx, "demo", get)
			if apierrors.IsForbidden(err) {
				return
			}
			if err != nil || time.Now().After(deadline) {
				t.Fatalf("K3s 未拒绝旧授权: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	denied(first, liveBlue)
	if _, err := service.GetResource(memberCtx, id, "pods", liveBlue, "demo", false); !errors.Is(err, kube.ErrResourceForbidden) {
		t.Fatalf("原生拒绝后业务请求应拒绝且不能使用管理身份: %v", err)
	}
	podRead(liveBlue, 403)
	podRead(liveGold, 200)
	t.Log("原生拒绝生效，EDO 无法读取已缓存的 Pod，另一命名空间不受影响")
	changed.Subjects = original
	if _, err := rbac.RoleBindings(liveBlue).Update(ctx, changed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	setRole := func(codes []string) {
		t.Helper()
		res := performJSONRequest(t, router, http.MethodPut, "/api/v1/roles/"+role+"/permissions", map[string]any{"permissions": codes}, admin)
		if res.Code != 200 {
			t.Fatalf("更新角色 HTTP %d: %s", res.Code, res.Body.String())
		}
	}
	setRole(base)
	// 先走一次业务访问触发的按需同步，再交给后台任务核验旧身份回收。
	if err := service.RequireResourcePermission(memberCtx, id, "pods", liveGold, "read", false); err != nil {
		t.Fatalf("业务项目首次访问未能同步变更后的角色: %v", err)
	}
	workers.Go(func() { _ = service.RunRBACSynchronization(bg) })
	second := identity(first)
	denied(first, liveGold)
	scale(second, liveGold, 403)
	setRole(full)
	third := identity(second)
	denied(second, liveGold)
	scale(third, liveGold, 200)
	t.Log("角色变更后台同步，旧主体均已失效")
	podUID := podRead(liveGold, 200)
	checkClosed := openRBACLiveStreams(t, router, user, project, id, liveGold, podUID)
	for _, grant := range state.Grants {
		if grant.Namespace == liveGold {
			policy(http.MethodDelete, "grants/"+grant.ID, map[string]any{})
			break
		}
	}
	start := time.Now()
	checkClosed()
	t.Logf("撤销命名空间后，Pod 日志和终端均断开，用时 %v", time.Since(start).Round(time.Millisecond))
	// Kubernetes 会先删旧绑定，控制面在清理完成后才提交同步成功状态。
	for deadline := time.Now().Add(16 * time.Second); ; {
		res := performJSONRequest(t, router, http.MethodGet, path+"/rbac", nil, admin)
		var current kube.RBACState
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &current) != nil || current.Status == "error" {
			t.Fatalf("撤权同步异常 HTTP %d: %s", res.Code, current.LastError)
		}
		if current.Status == "synced" && current.Revision == state.Revision && len(bindings()) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("撤权后绑定未收敛: %s，剩余 %d", current.Status, len(bindings()))
		}
		time.Sleep(250 * time.Millisecond)
	}
	denied(third, liveGold)
	podRead(liveGold, 403)
	podRead(liveBlue, 200)
	cancel()
	workers.Wait()
	policy(http.MethodPut, "mode", map[string]any{"enabled": false})
	policy(http.MethodPost, "sync", map[string]any{})
	roles, e1 := rbac.Roles("").List(ctx, selector)
	crs, e2 := rbac.ClusterRoles().List(ctx, selector)
	crbs, e3 := rbac.ClusterRoleBindings().List(ctx, selector)
	if state.Enabled || state.Status != "disabled" || e1 != nil || e2 != nil || e3 != nil || len(roles.Items)+len(bindings())+len(crs.Items)+len(crbs.Items) != 0 {
		t.Fatalf("关闭后仍有受管资源或核查失败: %v %v %v", e1, e2, e3)
	}
	t.Log("关闭映射后，K3s 剩余受管角色和绑定均为 0")
}
