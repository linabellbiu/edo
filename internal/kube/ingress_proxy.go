package kube

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"

	"edo/internal/database"
	corev1 "k8s.io/api/core/v1"
	networkv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

var (
	ErrProxyTarget  = errors.New("请核对域名、入口类、服务端口及证书配置")
	ErrProxyChanged = errors.New("代理目标或配置已变化，请重新检查")
	ErrProxyIssuer  = errors.New("签发机构未就绪，请检查名称、作用域及证书服务")
	ErrProxyClass   = errors.New("无法核对入口类，请检查名称及集群级网络读取权限")
	ErrProxyPreview = errors.New("请选择当前项目已由开放 PR 成功发布的专用服务")
)

type IngressProxyInput struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	ResourceIdentity
	Port         int32  `json:"port"`
	Host         string `json:"host"`
	Class        string `json:"class"`
	IssuerKind   string `json:"issuer_kind"`
	Issuer       string `json:"issuer"`
	Preview      bool   `json:"preview"`
	Confirmation string `json:"confirmation"`
}

type PreviewSource struct {
	workloadUID   string
	image         string
	TargetID      string `json:"-"`
	DeploymentID  string `json:"deployment_id"`
	ApplicationID string `json:"application_id"`
	RepositoryID  string `json:"repository_id"`
	Commit        string `json:"commit"`
	Number        int64  `json:"number"`
}

type IngressProxyResult struct {
	Name         string         `json:"name"`
	Controller   string         `json:"controller"`
	Host         string         `json:"host"`
	Certificate  string         `json:"certificate,omitempty"`
	Preview      *PreviewSource `json:"preview,omitempty"`
	Confirmation string         `json:"confirmation,omitempty"`
	UID          string         `json:"uid,omitempty"`
}

type VerifyPreviewSource func(context.Context, string, string, string) (*PreviewSource, error)

func proxyValid(in IngressProxyInput) bool {
	validIssuer := in.IssuerKind == "" && in.Issuer == "" || (in.IssuerKind == "Issuer" || in.IssuerKind == "ClusterIssuer") && len(validation.IsDNS1123Subdomain(in.Issuer)) == 0
	return validIssuer && in.Cluster != "" && len(in.Cluster) <= 64 && in.valid() && in.Port > 0 && in.Port <= 65535 &&
		len(validation.IsDNS1123Label(in.Namespace)) == 0 && len(validation.IsDNS1123Label(in.Service)) == 0 &&
		len(validation.IsDNS1123Subdomain(in.Class)) == 0 && len(validation.IsDNS1123Subdomain(in.Host)) == 0 &&
		strings.Contains(in.Host, ".") && net.ParseIP(in.Host) == nil
}

func proxyServiceMatches(in IngressProxyInput, service *corev1.Service) bool {
	if service.Namespace != in.Namespace || service.Name != in.Service || service.DeletionTimestamp != nil ||
		string(service.UID) != in.UID || service.ResourceVersion != in.ResourceVersion || service.Spec.Type == corev1.ServiceTypeExternalName {
		return false
	}
	for _, port := range service.Spec.Ports {
		if port.Port == in.Port && (port.Protocol == corev1.ProtocolTCP || port.Protocol == "") {
			return true
		}
	}
	return false
}

// PR 预览固定 EDO 模板发布的专用 Service、Deployment、选择器、当前发布编号和镜像。
func proxyPreview(ctx context.Context, q *clusterQueries, service *corev1.Service, verify VerifyPreviewSource) (*PreviewSource, error) {
	a := service.Annotations
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if verify == nil || scope.ProjectID == "" || scope.ProjectID != a["edo.io/project-id"] || a["edo.io/target-id"] == "" || a["edo.io/application-id"] == "" ||
		service.Spec.Selector["edo.io/target-id"] != a["edo.io/target-id"] || service.Spec.Selector["app.kubernetes.io/managed-by"] != "edo" {
		return nil, ErrProxyPreview
	}
	def, _ := ResourceType("deployments")
	read, _, err := authorizeResourceQuery(ctx, q, def, service.Namespace, "read", false)
	if err != nil {
		return nil, err
	}
	deployment, err := q.typed.AppsV1().Deployments(service.Namespace).Get(read, service.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"edo.io/project-id", "edo.io/target-id", "edo.io/application-id"} {
		if deployment.Annotations[key] != a[key] {
			return nil, ErrProxyPreview
		}
	}
	for key, value := range service.Spec.Selector {
		if deployment.Spec.Template.Labels[key] != value {
			return nil, ErrProxyPreview
		}
	}
	id := deployment.Spec.Template.Annotations["edo.io/deployment-id"]
	if id == "" || deployment.UID == "" || deployment.DeletionTimestamp != nil || len(deployment.Spec.Template.Spec.Containers) != 1 ||
		deployment.Status.ObservedGeneration < deployment.Generation || deployment.Status.ReadyReplicas < 1 ||
		deployment.Status.UpdatedReplicas != deployment.Status.Replicas || deployment.Status.AvailableReplicas != deployment.Status.Replicas {
		return nil, ErrProxyPreview
	}
	source, err := verify(ctx, id, string(deployment.UID), deployment.Spec.Template.Spec.Containers[0].Image)
	if err != nil {
		return nil, err
	}
	if source == nil || source.TargetID != a["edo.io/target-id"] || source.ApplicationID != a["edo.io/application-id"] || source.DeploymentID != id || source.Number <= 0 {
		return nil, ErrProxyPreview
	}
	source.workloadUID = string(deployment.UID)
	source.image = deployment.Spec.Template.Spec.Containers[0].Image
	return source, nil
}

func proxyIngress(in IngressProxyInput, service *corev1.Service, project string, preview *PreviewSource) *networkv1.Ingress {
	host := in.Host
	labels := map[string]string{"app.kubernetes.io/managed-by": "edo", "edo.io/domain-proxy": "true"}
	annotations := map[string]string{"edo.io/project-id": project, "edo.io/service-uid": in.UID}
	if preview != nil {
		host = "pr-" + strconv.FormatInt(preview.Number, 10) + "." + host
		labels["edo.io/pr-preview"] = "true"
		annotations["edo.io/pr-number"] = strconv.FormatInt(preview.Number, 10)
		annotations["edo.io/pr-commit"] = preview.Commit
		annotations["edo.io/deployment-id"] = preview.DeploymentID
		annotations["edo.io/application-id"] = preview.ApplicationID
		annotations["edo.io/repository-id"] = preview.RepositoryID
	}
	name := fmt.Sprintf("edo-proxy-%.20x", sha256.Sum256([]byte(host)))
	pathType := networkv1.PathTypePrefix
	path := networkv1.HTTPIngressPath{Path: "/", PathType: &pathType, Backend: networkv1.IngressBackend{Service: &networkv1.IngressServiceBackend{Name: in.Service, Port: networkv1.ServiceBackendPort{Number: in.Port}}}}
	ingress := &networkv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: in.Namespace, Labels: labels, Annotations: annotations},
		Spec: networkv1.IngressSpec{IngressClassName: &in.Class, Rules: []networkv1.IngressRule{{Host: host, IngressRuleValue: networkv1.IngressRuleValue{HTTP: &networkv1.HTTPIngressRuleValue{Paths: []networkv1.HTTPIngressPath{path}}}}}}}
	if preview != nil {
		ingress.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: service.Name, UID: service.UID}}
	}
	if in.IssuerKind != "" {
		key := "cert-manager.io/issuer"
		if in.IssuerKind == "ClusterIssuer" {
			key = "cert-manager.io/cluster-issuer"
		}
		annotations[key] = in.Issuer
		ingress.Spec.TLS = []networkv1.IngressTLS{{Hosts: []string{host}, SecretName: name + "-tls"}}
	}
	return ingress
}

func proxyReady(item *unstructured.Unstructured) bool {
	conditions, _, _ := unstructured.NestedSlice(item.Object, "status", "conditions")
	for _, condition := range conditions {
		state, _ := condition.(map[string]any)
		if state["type"] == "Ready" {
			generation, ok, _ := unstructured.NestedInt64(state, "observedGeneration")
			return state["status"] == "True" && (!ok || generation >= item.GetGeneration())
		}
	}
	return false
}

func issuerResource(resource string) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: resource}
}

func readProxyIssuer(ctx, nsCtx context.Context, q *clusterQueries, in IngressProxyInput) (*unstructured.Unstructured, error) {
	if in.IssuerKind == "" {
		return nil, nil
	}
	if in.IssuerKind == "ClusterIssuer" {
		return q.dynamic.Resource(issuerResource("clusterissuers")).Get(ctx, in.Issuer, metav1.GetOptions{})
	}
	return q.dynamic.Resource(issuerResource("issuers")).Namespace(in.Namespace).Get(nsCtx, in.Issuer, metav1.GetOptions{})
}

// CreateIngressProxy 只创建新规则，不接管已有 Ingress。校验和写入固定同一连接及命名空间。
func (s *Service) CreateIngressProxy(ctx context.Context, in IngressProxyInput, apply bool, verify VerifyPreviewSource, recheck func(context.Context) error) (*IngressProxyResult, error) {
	fail := func(public, err error) (*IngressProxyResult, error) {
		if err == nil {
			err = public
		}
		slog.WarnContext(ctx, "域名代理检查或创建失败", "operation", "ingress_proxy", "cluster_id", in.Cluster, "namespace", in.Namespace, "service", in.Service, "apply", apply, "err", err)
		return nil, public
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if !proxyValid(in) || scope.ProjectID == "" {
		return fail(ErrProxyTarget, ErrProxyTarget)
	}
	read, q, err := s.authorizeResourceOperation(ctx, in.Cluster, "services", in.Namespace, "read", false)
	if err != nil {
		return fail(err, err)
	}
	def, _ := ResourceType("ingresses")
	write, _, err := authorizeResourceQuery(ctx, q, def, in.Namespace, "create", false)
	if err != nil {
		return fail(err, err)
	}
	if !q.authorization.has("", "kubernetes.network.read") {
		return fail(ErrProxyClass, ErrRBACForbidden)
	}
	class, err := q.typed.NetworkingV1().IngressClasses().Get(ctx, in.Class, metav1.GetOptions{})
	if err != nil || class.Spec.Controller == "" || class.DeletionTimestamp != nil {
		return fail(ErrProxyClass, err)
	}
	issuer, err := readProxyIssuer(ctx, read, q, in)
	if err != nil || issuer != nil && (issuer.GetDeletionTimestamp() != nil || !proxyReady(issuer)) {
		return fail(ErrProxyIssuer, err)
	}
	service, err := q.typed.CoreV1().Services(in.Namespace).Get(read, in.Service, metav1.GetOptions{})
	if err != nil {
		return fail(resourceError("services", err), err)
	}
	if !proxyServiceMatches(in, service) {
		return fail(ErrProxyChanged, ErrProxyChanged)
	}
	var preview *PreviewSource
	if in.Preview {
		preview, err = proxyPreview(ctx, q, service, verify)
		if err != nil {
			return fail(ErrProxyPreview, err)
		}
	}
	ingress := proxyIngress(in, service, scope.ProjectID, preview)
	result := &IngressProxyResult{Name: ingress.Name, Host: ingress.Spec.Rules[0].Host, Controller: class.Spec.Controller, Preview: preview}
	if len(validation.IsDNS1123Subdomain(result.Host)) != 0 {
		return fail(ErrProxyTarget, ErrProxyTarget)
	}
	if len(ingress.Spec.TLS) > 0 {
		result.Certificate = ingress.Spec.TLS[0].SecretName
	}
	parts := []any{q.connectionVersion, scope.UserID, scope.ProjectID, ingress, in.ResourceVersion, class.UID, class.ResourceVersion}
	if issuer != nil {
		parts = append(parts, issuer.GetUID(), issuer.GetResourceVersion())
	}
	payload, err := json.Marshal(parts)
	if err != nil {
		return fail(ErrProxyChanged, err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	if apply && in.Confirmation != digest {
		return fail(ErrProxyChanged, ErrProxyChanged)
	}
	api := q.typed.NetworkingV1().Ingresses(in.Namespace)
	options := metav1.CreateOptions{FieldManager: "edo", FieldValidation: "Strict", DryRun: []string{metav1.DryRunAll}}
	if _, err := api.Create(write, ingress, options); err != nil {
		return fail(resourceError("ingresses", err), err)
	}
	if !apply {
		result.Confirmation = digest
		return result, nil
	}
	if recheck == nil {
		return fail(ErrRBACForbidden, ErrRBACForbidden)
	}
	if err := recheck(ctx); err != nil {
		return fail(ErrRBACForbidden, err)
	}
	current, err := q.typed.CoreV1().Services(in.Namespace).Get(read, in.Service, metav1.GetOptions{})
	if err != nil || !proxyServiceMatches(in, current) {
		return fail(ErrProxyChanged, err)
	}
	if preview != nil {
		// 平台 PR 核验可能较慢，写入前再核对工作负载，避免在等待期间切换了版本。
		_, err = proxyPreview(ctx, q, current, func(_ context.Context, id, uid, image string) (*PreviewSource, error) {
			if id != preview.DeploymentID || uid != preview.workloadUID || image != preview.image {
				return nil, ErrProxyChanged
			}
			return preview, nil
		})
		if err != nil {
			return fail(ErrProxyChanged, err)
		}
	}
	options.DryRun = nil
	saved, err := api.Create(write, ingress, options)
	if err != nil {
		return fail(resourceError("ingresses", err), err)
	}
	s.invalidateResourceQueries(in.Cluster, "ingresses")
	result.UID = string(saved.UID)
	return result, nil
}

// IngressCertificateStatus 只读取当前入口对应的证书状态，不读取证书密钥。
func (s *Service) IngressCertificateStatus(ctx context.Context, cluster, namespace, name, uid string) (state string, resultErr error) {
	defer func() {
		if resultErr != nil {
			slog.WarnContext(ctx, "验证入口证书状态失败", "operation", "ingress_certificate", "cluster_id", cluster, "namespace", namespace, "name", name, "err", resultErr)
		}
	}()
	if len(validation.IsDNS1123Subdomain(name)) > 0 || uid == "" {
		return "", ErrInvalidResource
	}
	ctx, q, err := s.authorizeResourceOperation(ctx, cluster, "ingresses", namespace, "read", false)
	if err != nil {
		return "", err
	}
	ingress, err := q.typed.NetworkingV1().Ingresses(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", resourceError("ingresses", err)
	}
	if string(ingress.UID) != uid || len(ingress.Spec.TLS) != 1 || len(ingress.Spec.Rules) != 1 || ingress.Labels["edo.io/domain-proxy"] != "true" {
		return "", ErrResourceConflict
	}
	tls := ingress.Spec.TLS[0]
	if len(validation.IsDNS1123Subdomain(tls.SecretName)) != 0 {
		return "", ErrInvalidResource
	}
	cert, err := q.dynamic.Resource(issuerResource("certificates")).Namespace(namespace).Get(ctx, tls.SecretName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "pending", nil
	}
	if err != nil {
		return "", resourceError("certificates", err)
	}
	secret, _, _ := unstructured.NestedString(cert.Object, "spec", "secretName")
	dns, _, _ := unstructured.NestedStringSlice(cert.Object, "spec", "dnsNames")
	if secret != tls.SecretName || len(dns) != 1 || dns[0] != ingress.Spec.Rules[0].Host || !metav1.IsControlledBy(cert, ingress) {
		return "", ErrResourceConflict
	}
	if proxyReady(cert) {
		return "ready", nil
	}
	return "pending", nil
}
