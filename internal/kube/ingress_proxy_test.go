package kube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"edo/internal/database"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestIngressProxyControllerTLSAndResourceCheck(t *testing.T) {
	for _, controller := range []string{"nginx.org/ingress-controller", "apisix.apache.org/ingress-controller"} {
		t.Run(controller, func(t *testing.T) {
			var writes, dry atomic.Int32
			server := resourceTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /apis/networking.k8s.io/v1/ingressclasses/team":
					fmt.Fprintf(w, `{"apiVersion":"networking.k8s.io/v1","kind":"IngressClass","metadata":{"name":"team","uid":"class","resourceVersion":"11"},"spec":{"controller":%q}}`, controller)
				case "GET /apis/cert-manager.io/v1/namespaces/dev/issuers/alpha":
					io.WriteString(w, `{"apiVersion":"cert-manager.io/v1","kind":"Issuer","metadata":{"name":"alpha","uid":"issuer","resourceVersion":"2"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`)
				case "GET /api/v1/namespaces/dev/services/site":
					io.WriteString(w, `{"apiVersion":"v1","kind":"Service","metadata":{"name":"site","namespace":"dev","uid":"uid","resourceVersion":"10"},"spec":{"ports":[{"port":8080,"protocol":"TCP"}]}}`)
				case "POST /apis/networking.k8s.io/v1/namespaces/dev/ingresses":
					if r.URL.Query().Get("dryRun") == "All" {
						dry.Add(1)
					} else {
						writes.Add(1)
					}
					io.WriteString(w, `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","metadata":{"uid":"ingress","resourceVersion":"9"}}`)
				default:
					t.Errorf("意外请求 %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			})
			s := newKubeTestService(t, 3*time.Second)
			id := createKubeTestCluster(t, s, server)
			ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: database.DefaultDepartmentID, ProjectID: database.DefaultProjectID(database.DefaultDepartmentID)})
			input := IngressProxyInput{Cluster: id, Namespace: "dev", Service: "site", ResourceIdentity: ResourceIdentity{"uid", "10"}, Class: "team", Host: "app.example.test", Port: 8080, IssuerKind: "Issuer", Issuer: "alpha"}
			checked, err := s.CreateIngressProxy(ctx, input, false, nil, nil)
			if err != nil || checked.Controller != controller || checked.Certificate == "" || checked.Confirmation == "" || writes.Load() != 0 || dry.Load() != 1 {
				t.Fatalf("检查未绑定目标或产生写入: %+v %v", checked, err)
			}
			input.Confirmation = checked.Confirmation
			changed := input
			changed.Host = "other.example.test"
			allow := func(context.Context) error { return nil }
			if _, err := s.CreateIngressProxy(ctx, changed, true, nil, allow); !errors.Is(err, ErrProxyChanged) {
				t.Fatalf("确认后更换域名被接受: %v", err)
			}
			changed = input
			changed.ResourceVersion = "20"
			if _, err := s.CreateIngressProxy(ctx, changed, true, nil, allow); !errors.Is(err, ErrProxyChanged) {
				t.Fatalf("旧服务版本被接受: %v", err)
			}
			if _, err := s.CreateIngressProxy(ctx, input, true, nil, func(context.Context) error { return ErrRBACForbidden }); !errors.Is(err, ErrRBACForbidden) || writes.Load() != 0 {
				t.Fatalf("撤权后写入: %v", err)
			}
			result, err := s.CreateIngressProxy(ctx, input, true, nil, allow)
			if err != nil || result.UID != "ingress" || writes.Load() != 1 || dry.Load() != 3 {
				t.Fatalf("代理实际创建次数错误: %+v %v", result, err)
			}
		})
	}
}

func TestIngressProxyPreviewOwnerAndCertificate(t *testing.T) {
	in := IngressProxyInput{Namespace: "dev", Service: "site", ResourceIdentity: ResourceIdentity{"uid", "10"}, Class: "team", Host: "app.example.test", Port: 8080, IssuerKind: "ClusterIssuer", Issuer: "alpha"}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "site", UID: "uid", Namespace: "dev", ResourceVersion: "10"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 8080, Protocol: "UDP"}}}}
	if proxyServiceMatches(in, service) {
		t.Fatal("不能代理 UDP 端口")
	}
	obj := proxyIngress(in, service, "project", &PreviewSource{Number: 51, DeploymentID: "dep", Commit: "abc"})
	if obj.Spec.Rules[0].Host != "pr-51.app.example.test" || obj.Spec.TLS[0].Hosts[0] != obj.Spec.Rules[0].Host || obj.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Port.Number != 8080 || obj.Annotations["cert-manager.io/cluster-issuer"] != "alpha" || obj.OwnerReferences[0].UID != "uid" {
		t.Fatalf("PR 路由未固定目标: %+v", obj)
	}
}

func TestIngressProxyCertificatesAreReadOnly(t *testing.T) {
	rules := rbacRules(map[string]bool{"kubernetes.network.read": true}, "dev", false)
	if !mappedRuleAllows(rules, "cert-manager.io", "certificates", "get") || mappedRuleAllows(rules, "cert-manager.io", "certificates", "create") || mappedRuleAllows(rules, "", "secrets", "get") || mappedRuleAllows(rules, "cert-manager.io", "clusterissuers", "get") {
		t.Fatal("证书读取超出命名空间或者可写入")
	}
}

func TestIngressProxyCertManagerReadinessUsesControllerOwner(t *testing.T) {
	var owner atomic.Bool
	server := resourceTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/networking.k8s.io/v1/namespaces/dev/ingresses/site":
			io.WriteString(w, `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","metadata":{"uid":"owned","name":"site","namespace":"dev","labels":{"edo.io/domain-proxy":"true"}},"spec":{"tls":[{"hosts":["site.example.test"],"secretName":"site-tls"}],"rules":[{"host":"site.example.test"}]}}`)
		case "/apis/cert-manager.io/v1/namespaces/dev/certificates/site-tls":
			uid := "other"
			if owner.Load() {
				uid = "owned"
			}
			fmt.Fprintf(w, `{"apiVersion":"cert-manager.io/v1","kind":"Certificate","metadata":{"name":"site-tls","ownerReferences":[{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","name":"site","uid":%q,"controller":true}]},"spec":{"secretName":"site-tls","dnsNames":["site.example.test"]},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`, uid)
		default:
			t.Errorf("不能读取证书密钥或其他资源: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	s := newKubeTestService(t, 2*time.Second)
	id := createKubeTestCluster(t, s, server)
	if _, err := s.IngressCertificateStatus(t.Context(), id, "dev", "site", "owned"); !errors.Is(err, ErrResourceConflict) {
		t.Fatalf("不能复用其他入口签发的证书: %v", err)
	}
	owner.Store(true)
	if state, err := s.IngressCertificateStatus(t.Context(), id, "dev", "site", "owned"); err != nil || state != "ready" {
		t.Fatalf("确认相同归属证书状态失败: %s %v", state, err)
	}
}
