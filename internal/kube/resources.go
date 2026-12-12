package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

var (
	ErrInvalidResource   = errors.New("资源参数无效，请检查名称、命名空间和配置")
	ErrResourceNotFound  = errors.New("资源已不存在，请刷新列表")
	ErrResourceConflict  = errors.New("资源已被修改，请刷新后重试")
	ErrResourceForbidden = errors.New("集群凭据没有此操作的权限")
	ErrResourceProtected = errors.New("不允许删除系统命名空间")
)

type ResourceDefinition struct {
	Resource   string `json:"resource"`
	Kind       string `json:"kind"`
	APIVersion string `json:"api_version"`
	Group      string `json:"group"`
	Namespaced bool   `json:"namespaced"`
	Permission string `json:"permission"`
	Create     bool   `json:"create"`
	Update     bool   `json:"update"`
	Delete     bool   `json:"delete"`
}

var resourceDefinitions = []ResourceDefinition{
	{"nodes", "Node", "v1", "nodes", false, "kubernetes.node", false, true, false},
	{"namespaces", "Namespace", "v1", "namespaces", false, "kubernetes.config", true, true, true},
	{"limitranges", "LimitRange", "v1", "namespaces", true, "kubernetes.namespace_policy", true, true, true},
	{"resourcequotas", "ResourceQuota", "v1", "namespaces", true, "kubernetes.namespace_policy", true, true, true},
	{"serviceaccounts", "ServiceAccount", "v1", "namespaces", true, "kubernetes.service_account", true, true, true},
	{"deployments", "Deployment", "apps/v1", "workloads", true, "kubernetes.workload", true, true, true},
	{"horizontalpodautoscalers", "HorizontalPodAutoscaler", "autoscaling/v2", "workloads", true, "kubernetes.workload", true, true, true},
	{"statefulsets", "StatefulSet", "apps/v1", "workloads", true, "kubernetes.workload", true, true, true},
	{"daemonsets", "DaemonSet", "apps/v1", "workloads", true, "kubernetes.workload", true, true, true},
	{"jobs", "Job", "batch/v1", "workloads", true, "kubernetes.workload", true, false, true},
	{"cronjobs", "CronJob", "batch/v1", "workloads", true, "kubernetes.workload", true, true, true},
	{"pods", "Pod", "v1", "workloads", true, "kubernetes.workload", true, false, true},
	{"configmaps", "ConfigMap", "v1", "config", true, "kubernetes.config", true, true, true},
	{"secrets", "Secret", "v1", "config", true, "kubernetes.config", true, true, true},
	{"persistentvolumeclaims", "PersistentVolumeClaim", "v1", "config", true, "kubernetes.storage", true, true, true},
	{"persistentvolumes", "PersistentVolume", "v1", "config", false, "kubernetes.storage", false, false, true},
	{"storageclasses", "StorageClass", "storage.k8s.io/v1", "config", false, "kubernetes.storage", false, false, true},
	{"services", "Service", "v1", "network", true, "kubernetes.network", true, true, true},
	{"ingresses", "Ingress", "networking.k8s.io/v1", "network", true, "kubernetes.network", true, true, true},
	{"networkpolicies", "NetworkPolicy", "networking.k8s.io/v1", "network", true, "kubernetes.network", true, true, true},
}

func ResourceDefinitions() []ResourceDefinition {
	return append([]ResourceDefinition(nil), resourceDefinitions...)
}

func ResourceReadPermissions() []string {
	permissions := []string{}
	seen := map[string]bool{}
	for _, def := range resourceDefinitions {
		permission := def.Permission + ".read"
		if !seen[permission] {
			permissions = append(permissions, permission)
			seen[permission] = true
		}
	}
	return permissions
}

func ResourceType(resource string) (ResourceDefinition, bool) {
	for _, def := range resourceDefinitions {
		if def.Resource == resource {
			return def, true
		}
	}
	return ResourceDefinition{}, false
}

func (d ResourceDefinition) gvr() schema.GroupVersionResource {
	gv, _ := schema.ParseGroupVersion(d.APIVersion)
	return gv.WithResource(d.Resource)
}

type ResourceList struct {
	Items    []map[string]any `json:"items"`
	Continue string           `json:"continue"`
}

type ResourceIdentity struct {
	UID             string `json:"uid"`
	ResourceVersion string `json:"resource_version"`
}

func (i ResourceIdentity) valid() bool {
	return i.UID != "" && len(i.UID) <= 128 && i.ResourceVersion != "" && len(i.ResourceVersion) <= 128
}

// 只代理已登记的资源；项目归属由 RESTConfig 查询集群时检查。
func (s *Service) resourceClient(ctx context.Context, clusterID, resource, namespace string, all bool) (dynamic.ResourceInterface, ResourceDefinition, error) {
	def, ok := ResourceType(resource)
	if !ok {
		return nil, def, ErrInvalidResource
	}
	if def.Namespaced {
		if namespace == "*" && all {
			namespace = ""
		} else if len(validation.IsDNS1123Label(namespace)) != 0 {
			return nil, def, ErrInvalidResource
		}
	} else if namespace != "" && namespace != "*" {
		return nil, def, ErrInvalidResource
	}
	client, err := s.dynamicClient(ctx, clusterID)
	if err != nil {
		return nil, def, err
	}
	if def.Namespaced {
		return client.Resource(def.gvr()).Namespace(namespace), def, nil
	}
	return client.Resource(def.gvr()), def, nil
}

func (s *Service) ListResources(ctx context.Context, clusterID, resource, namespace, continuation string) (*ResourceList, error) {
	if len(continuation) > 16384 || len(continuation) > 8192 && !strings.HasPrefix(continuation, scopedContinuationPrefix) {
		return nil, ErrInvalidResource
	}
	def, ok := ResourceType(resource)
	if !ok {
		return nil, ErrInvalidResource
	}
	if def.Namespaced {
		if namespace == "*" {
			namespace = ""
		} else if len(validation.IsDNS1123Label(namespace)) != 0 {
			return nil, ErrInvalidResource
		}
	} else if namespace != "" && namespace != "*" {
		return nil, ErrInvalidResource
	}
	if !def.Namespaced {
		namespace = ""
	}
	list, err := s.listObservedResources(ctx, clusterID, def, namespace, metav1.ListOptions{Limit: 500, Continue: continuation})
	if err != nil {
		return nil, resourceError(resource, err)
	}
	result := &ResourceList{Items: make([]map[string]any, 0, len(list.Items)), Continue: list.GetContinue()}
	for _, item := range list.Items {
		result.Items = append(result.Items, resourceView(resource, &item, false))
	}
	return result, nil
}

func (s *Service) GetResource(ctx context.Context, clusterID, resource, namespace, name string, reveal bool) (map[string]any, error) {
	if len(validation.IsDNS1123Subdomain(name)) != 0 {
		return nil, ErrInvalidResource
	}
	scope := namespace
	if resource == "namespaces" {
		scope = name
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, clusterID, resource, scope, "read", false)
	if err != nil {
		return nil, err
	}
	if !reveal && s.inventoryRead(ctx) {
		def, _ := ResourceType(resource)
		item, err := s.inventoryGet(ctx, query, def, namespace, name)
		if err != nil {
			return nil, resourceError(resource, err)
		}
		return resourceView(resource, item, false), nil
	}
	client, _, err := s.resourceClient(ctx, clusterID, resource, namespace, false)
	if err != nil {
		return nil, err
	}
	item, err := client.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, resourceError(resource, err)
	}
	return resourceView(resource, item, reveal), nil
}

func resourceView(resource string, item *unstructured.Unstructured, reveal bool) map[string]any {
	if _, delivery := progressiveDeliveryDefinition(resource); delivery {
		return progressiveDeliveryView(resource, item)
	}
	copy := item.DeepCopy()
	unstructured.RemoveNestedField(copy.Object, "metadata", "managedFields")
	annotations := copy.GetAnnotations()
	delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
	if resource == "nodes" {
		// K3s / RKE2 的节点环境注解可能带有加入令牌，不进入普通详情及 YAML。
		delete(annotations, "k3s.io/node-env")
		delete(annotations, "rke2.io/node-env")
	}
	copy.SetAnnotations(annotations)
	if resource == "serviceaccounts" {
		// 账户管理只展示镜像拉取凭据引用，不传递旧版服务账户令牌的 Secret 引用。
		delete(copy.Object, "secrets")
	}
	if resource == "secrets" {
		if data, present, _ := unstructured.NestedMap(copy.Object, "data"); present {
			keys := []any{}
			for key := range data {
				keys = append(keys, key)
			}
			copy.Object["keys"] = keys
		} else if _, ok := copy.Object["keys"]; !ok {
			copy.Object["keys"] = []any{}
		}
		// 注解也可能带有密钥，不能通过普通详情绕过密钥查看权限。
		copy.SetAnnotations(nil)
		if !reveal {
			delete(copy.Object, "data")
			delete(copy.Object, "stringData")
		}
	}
	return copy.Object
}

func (s *Service) SaveResource(ctx context.Context, clusterID, resource, namespace, name string, object map[string]any, create bool) (map[string]any, error) {
	// Public writes never inherit a private execute intent from another call.
	ctx = context.WithValue(ctx, resourceOperationIntentKey{}, resourceOperationIntent{})
	return s.saveResource(ctx, clusterID, resource, namespace, name, object, create, false)
}

// 使用与保存相同的字段和权限边界，由集群执行校验，但不持久化资源。
func (s *Service) ValidateResource(ctx context.Context, clusterID, resource, namespace, name string, object map[string]any) error {
	ctx = context.WithValue(ctx, resourceOperationIntentKey{}, resourceOperationIntent{})
	_, err := s.saveResource(ctx, clusterID, resource, namespace, name, object, false, true)
	return err
}

// 新建校验复用创建白名单及身份检查，不要求或接受已有对象的 UID 和版本。
func (s *Service) ValidateResourceCreate(ctx context.Context, clusterID, resource, namespace, name string, object map[string]any) error {
	ctx = context.WithValue(ctx, resourceOperationIntentKey{}, resourceOperationIntent{})
	_, err := s.saveResource(ctx, clusterID, resource, namespace, name, object, true, true)
	return err
}

func (s *Service) saveResource(ctx context.Context, clusterID, resource, namespace, name string, object map[string]any, create, dryRun bool) (map[string]any, error) {
	action := "update"
	if create {
		action = "create"
	} else if intent, ok := ctx.Value(resourceOperationIntentKey{}).(resourceOperationIntent); ok && intent.clusterID == clusterID && intent.resource == resource && intent.namespace == namespace && intent.action == "execute" {
		action = "execute"
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, clusterID, resource, namespace, action, false)
	if err != nil {
		return nil, err
	}
	client, def, err := s.resourceClient(ctx, clusterID, resource, namespace, false)
	if err != nil {
		return nil, err
	}
	if (create && !def.Create) || (!create && !def.Update) {
		return nil, ErrInvalidResource
	}
	if err := validateResourceObject(def, namespace, name, object, create); err != nil {
		return nil, err
	}
	var result *unstructured.Unstructured
	var dryRunOptions []string
	if dryRun {
		dryRunOptions = []string{metav1.DryRunAll}
	}
	if create {
		result, err = client.Create(ctx, &unstructured.Unstructured{Object: object}, metav1.CreateOptions{FieldManager: "edo", FieldValidation: "Strict", DryRun: dryRunOptions})
	} else {
		body, encodeErr := json.Marshal(object)
		if encodeErr != nil {
			return nil, ErrInvalidResource
		}
		result, err = client.Patch(ctx, name, types.MergePatchType, body, metav1.PatchOptions{FieldManager: "edo", FieldValidation: "Strict", DryRun: dryRunOptions})
	}
	if err != nil {
		return nil, resourceError(resource, err)
	}
	if !dryRun {
		s.invalidateResourceQueries(clusterID, resource)
	}
	if query.authorization.identityBound() {
		if err := s.validateQueryAuthorization(ctx, query); err != nil {
			query.stop()
			return nil, err
		}
	}
	return mutationResourceView(query.authorization, def, namespace, result), nil
}

func validateResourceObject(def ResourceDefinition, namespace, name string, object map[string]any, create bool) error {
	item := &unstructured.Unstructured{Object: object}
	if item.GetName() != name || len(validation.IsDNS1123Subdomain(name)) != 0 || item.GetNamespace() != namespace {
		return ErrInvalidResource
	}
	if def.Resource == "namespaces" && len(validation.IsDNS1123Label(name)) != 0 {
		return ErrInvalidResource
	}
	if item.GetKind() != def.Kind || item.GetAPIVersion() != def.APIVersion {
		return ErrInvalidResource
	}
	if !create && !(ResourceIdentity{UID: string(item.GetUID()), ResourceVersion: item.GetResourceVersion()}).valid() {
		return ErrInvalidResource
	}
	if create && (item.GetUID() != "" || item.GetResourceVersion() != "") {
		return ErrInvalidResource
	}
	allowed := map[string]bool{"apiVersion": true, "kind": true, "metadata": true, "spec": true}
	if def.Resource == "configmaps" {
		allowed["data"], allowed["binaryData"], allowed["immutable"] = true, true, true
	}
	if def.Resource == "secrets" {
		allowed["data"], allowed["stringData"], allowed["type"], allowed["immutable"] = true, true, true, true
	}
	if def.Resource == "serviceaccounts" {
		delete(allowed, "spec")
		allowed["automountServiceAccountToken"], allowed["imagePullSecrets"] = true, true
	}
	for key := range object {
		if !allowed[key] {
			return ErrInvalidResource
		}
	}
	metadata, ok := object["metadata"].(map[string]any)
	if !ok {
		return ErrInvalidResource
	}
	for key := range metadata {
		switch key {
		case "name", "namespace", "uid", "resourceVersion", "labels", "annotations":
		default:
			return ErrInvalidResource
		}
	}
	// 节点只能改调度、标签和污点，不能从控制台修改节点身份或能力。
	if def.Resource == "nodes" {
		spec, _, err := unstructured.NestedMap(object, "spec")
		if err != nil {
			return ErrInvalidResource
		}
		for key := range spec {
			if key != "unschedulable" && key != "taints" {
				return ErrInvalidResource
			}
		}
	}
	return nil
}

func (s *Service) DeleteResource(ctx context.Context, clusterID, resource, namespace, name string, identity ResourceIdentity) error {
	if !identity.valid() || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return ErrInvalidResource
	}
	ctx, _, err := s.authorizeResourceOperation(ctx, clusterID, resource, namespace, "delete", false)
	if err != nil {
		return err
	}
	client, def, err := s.resourceClient(ctx, clusterID, resource, namespace, false)
	if err != nil {
		return err
	}
	if !def.Delete {
		return ErrInvalidResource
	}
	if resource == "namespaces" && (name == "default" || strings.HasPrefix(name, "kube-")) {
		return ErrResourceProtected
	}
	uid := types.UID(identity.UID)
	policy := metav1.DeletePropagationBackground
	err = client.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &identity.ResourceVersion}, PropagationPolicy: &policy})
	if err == nil {
		s.invalidateResourceQueries(clusterID, resource)
	}
	return resourceError(resource, err)
}

type ResourceAction struct {
	ResourceIdentity
	Action   string             `json:"action"`
	Replicas int64              `json:"replicas"`
	Debug    *PodDebugContainer `json:"debug,omitempty"`
}

func (s *Service) ResourceAction(ctx context.Context, clusterID, resource, namespace, name string, input ResourceAction) (map[string]any, error) {
	if !input.ResourceIdentity.valid() {
		return nil, ErrInvalidResource
	}
	def, ok := ResourceType(resource)
	if !ok {
		return nil, ErrInvalidResource
	}
	spec := map[string]any{}
	switch input.Action {
	case "cordon", "uncordon":
		if resource != "nodes" {
			return nil, ErrInvalidResource
		}
		spec["unschedulable"] = input.Action == "cordon"
	case "scale":
		if (resource != "deployments" && resource != "statefulsets") || input.Replicas < 0 || input.Replicas > 1000 {
			return nil, ErrInvalidResource
		}
		spec["replicas"] = input.Replicas
	case "restart":
		if resource != "deployments" && resource != "statefulsets" && resource != "daemonsets" {
			return nil, ErrInvalidResource
		}
		spec["template"] = map[string]any{"metadata": map[string]any{"annotations": map[string]any{"edo.dev/restarted-at": time.Now().UTC().Format(time.RFC3339Nano)}}}
	case "suspend", "resume":
		if resource != "cronjobs" {
			return nil, ErrInvalidResource
		}
		spec["suspend"] = input.Action == "suspend"
	case "debug":
		if resource != "pods" || input.Debug == nil {
			return nil, ErrInvalidResource
		}
		return s.addPodDebugContainer(ctx, clusterID, namespace, name, input.ResourceIdentity, *input.Debug)
	default:
		return nil, ErrInvalidResource
	}
	action := "execute"
	if resource == "nodes" {
		action = "update"
	}
	ctx, _, err := s.authorizeResourceOperation(ctx, clusterID, resource, namespace, action, false)
	if err != nil {
		return nil, err
	}
	object := map[string]any{"apiVersion": def.APIVersion, "kind": def.Kind, "metadata": map[string]any{"name": name, "namespace": namespace, "uid": input.UID, "resourceVersion": input.ResourceVersion}, "spec": spec}
	return s.saveResource(ctx, clusterID, resource, namespace, name, object, false, false)
}

func (s *Service) ResourceEvents(ctx context.Context, clusterID, resource, namespace, name, uid string) ([]corev1.Event, error) {
	if uid == "" || len(uid) > 128 {
		return nil, ErrInvalidResource
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, clusterID, resource, namespace, "read", false)
	if err != nil {
		return nil, err
	}
	// Events can contain Pod messages independently of the target object's
	// resource family. Their native read dependency needs its own exact scope.
	if err := s.RequireResourcePermission(ctx, clusterID, "pods", namespace, "read", namespace == ""); err != nil {
		return nil, err
	}
	obj, err := s.GetResource(ctx, clusterID, resource, namespace, name, false)
	if err != nil {
		return nil, err
	}
	if string((&unstructured.Unstructured{Object: obj}).GetUID()) != uid {
		return nil, ErrResourceConflict
	}
	if s.inventoryRead(ctx) {
		events, _, err := inventoryTypedList[corev1.Event](ctx, s, query, inventoryEvents, namespace, metav1.ListOptions{FieldSelector: "involvedObject.uid=" + uid, Limit: 200})
		return events, err
	}
	client, err := s.Clientset(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	return listEventsForUID(ctx, client, resource, namespace, uid)
}

// 只读取当前 Deployment 确实拥有的副本集事件。
func (s *Service) DeploymentReplicaSetEvents(ctx context.Context, clusterID, namespace, name, uid, replicaSet, replicaSetUID string) ([]corev1.Event, error) {
	ctx, queries, _, err := s.readOwnedDeploymentReplicaSet(ctx, clusterID, namespace, name, uid, replicaSet, replicaSetUID)
	if err != nil {
		return nil, err
	}
	if s.inventoryRead(ctx) {
		events, _, err := inventoryTypedList[corev1.Event](ctx, s, queries, inventoryEvents, namespace, metav1.ListOptions{FieldSelector: "involvedObject.uid=" + replicaSetUID, Limit: 200})
		return events, err
	}
	return listEventsForUID(ctx, queries.typed, "replicasets", namespace, replicaSetUID)
}

func (s *Service) DeploymentReplicaSetManifest(ctx context.Context, clusterID, namespace, name, uid, replicaSet, replicaSetUID string) (*appsv1.ReplicaSet, error) {
	_, _, result, err := s.readOwnedDeploymentReplicaSet(ctx, clusterID, namespace, name, uid, replicaSet, replicaSetUID)
	if err != nil {
		return nil, err
	}
	result.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"}
	result.ManagedFields = nil
	return result, nil
}

func (s *Service) readOwnedDeploymentReplicaSet(ctx context.Context, clusterID, namespace, name, uid, replicaSet, replicaSetUID string) (context.Context, *clusterQueries, *appsv1.ReplicaSet, error) {
	if uid == "" || len(uid) > 128 || replicaSetUID == "" || len(replicaSetUID) > 128 ||
		len(validation.IsDNS1123Subdomain(name)) != 0 || len(validation.IsDNS1123Subdomain(replicaSet)) != 0 {
		return ctx, nil, nil, ErrInvalidResource
	}
	ctx, query, err := s.authorizeResourceOperation(ctx, clusterID, "deployments", namespace, "read", false)
	if err != nil {
		return ctx, nil, nil, err
	}
	podType, _ := ResourceType("pods")
	if !query.authorization.permitsResourceOperation(podType, namespace, "read", false) {
		return ctx, nil, nil, ErrRBACForbidden
	}
	deployment, err := s.GetResource(ctx, clusterID, "deployments", namespace, name, false)
	if err != nil {
		return ctx, nil, nil, resourceError("deployments", err)
	}
	if string((&unstructured.Unstructured{Object: deployment}).GetUID()) != uid {
		return ctx, nil, nil, ErrResourceConflict
	}
	var rs *appsv1.ReplicaSet
	if s.inventoryRead(ctx) {
		var item *unstructured.Unstructured
		item, err = s.inventoryGet(ctx, query, inventoryReplicaSets, namespace, replicaSet)
		if err == nil {
			rs = &appsv1.ReplicaSet{}
			err = runtime.DefaultUnstructuredConverter.FromUnstructured(item.Object, rs)
		}
	} else {
		rs, err = query.typed.AppsV1().ReplicaSets(namespace).Get(ctx, replicaSet, metav1.GetOptions{})
	}
	if err != nil {
		return ctx, nil, nil, resourceError("replicasets", err)
	}
	owner := metav1.GetControllerOf(rs)
	if string(rs.UID) != replicaSetUID || owner == nil || owner.Kind != "Deployment" || string(owner.UID) != uid {
		return ctx, nil, nil, ErrResourceConflict
	}
	return ctx, query, rs, nil
}

func listEventsForUID(ctx context.Context, client kubernetes.Interface, resource, namespace, uid string) ([]corev1.Event, error) {
	events, err := client.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.uid=" + uid, Limit: 200})
	if err != nil {
		return nil, resourceError(resource, err)
	}
	if events.Items == nil {
		return []corev1.Event{}, nil
	}
	return events.Items, nil
}

func (s *Service) PodLogs(ctx context.Context, clusterID, namespace, pod, container string, tail int64, follow, timestamps bool, expectedUID ...string) (io.ReadCloser, error) {
	if len(expectedUID) > 1 || len(expectedUID) == 1 && len(expectedUID[0]) > 128 {
		return nil, ErrInvalidResource
	}
	uid := ""
	if len(expectedUID) == 1 {
		uid = expectedUID[0]
	}
	return s.podLogs(ctx, clusterID, namespace, pod, container, tail, follow, timestamps, false, uid)
}

// PodLogSnapshot 只读取有限历史日志，允许查看上一次退出的容器，不订阅后续输出。
func (s *Service) PodLogSnapshot(ctx context.Context, clusterID, namespace, pod, container string, tail int64, previous bool) (io.ReadCloser, error) {
	return s.podLogs(ctx, clusterID, namespace, pod, container, tail, false, true, previous, "")
}

func (s *Service) podLogs(ctx context.Context, clusterID, namespace, pod, container string, tail int64, follow, timestamps, previous bool, expectedUID string) (io.ReadCloser, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(pod)) != 0 || len(validation.IsDNS1123Label(container)) != 0 || tail < 1 || tail > 5000 {
		return nil, ErrInvalidResource
	}
	ctx, _, err := s.authorizeResourceOperation(ctx, clusterID, "pods", namespace, "read", false)
	if err != nil {
		return nil, err
	}
	lease, cancel, err := s.WithClusterAuthorizationLease(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	cfg, err := s.RESTConfig(lease, clusterID)
	if err != nil {
		cancel()
		return nil, err
	}
	// 日志流由请求取消和长连接授权控制，不使用普通 API 请求的总超时。
	identityTimeout := cfg.Timeout
	if identityTimeout <= 0 {
		identityTimeout = 15 * time.Second
	}
	cfg.Timeout = 0
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		cancel()
		return nil, err
	}
	checkIdentity := func() error {
		if expectedUID == "" {
			return nil
		}
		checkContext, stop := context.WithTimeout(lease, identityTimeout)
		defer stop()
		current, err := client.CoreV1().Pods(namespace).Get(checkContext, pod, metav1.GetOptions{})
		if err != nil {
			return resourceError("pods", err)
		}
		if string(current.UID) != expectedUID {
			return ErrResourceConflict
		}
		return nil
	}
	if err := checkIdentity(); err != nil {
		cancel()
		return nil, err
	}
	stream, err := client.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container, TailLines: &tail, Follow: follow, Timestamps: timestamps, Previous: previous}).Stream(lease)
	if err != nil {
		cancel()
		return nil, resourceError("pods", err)
	}
	// Kubernetes 日志接口没有 UID 前置条件，握手后再核对一次，避免核对与开流之间发生同名重建。
	if err := checkIdentity(); err != nil {
		_ = stream.Close()
		cancel()
		return nil, err
	}
	return &authorizationReadCloser{ReadCloser: stream, stop: func() bool { return false }, cancel: cancel}, nil
}

// Secret 的 API 错误可能复述提交内容，只保留诊断所需的状态码和原因。
func resourceError(resource string, err error) error {
	if err == nil {
		return nil
	}
	// Internal validation/scope errors are already stable and must retain their
	// identity, especially when Secret API errors are deliberately redacted.
	for _, stable := range []error{ErrClusterNotFound, ErrInvalidCluster, ErrInvalidResource, ErrResourceNotFound, ErrResourceConflict, ErrResourceForbidden, ErrResourceProtected, ErrRBACForbidden, ErrRBACSyncPending, ErrInventoryPending, ErrInventoryTooLarge} {
		if errors.Is(err, stable) {
			return err
		}
	}
	var stable error
	switch {
	case apierrors.IsNotFound(err):
		stable = ErrResourceNotFound
	case apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		stable = ErrResourceConflict
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		stable = ErrResourceForbidden
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		stable = ErrInvalidResource
	default:
		stable = ErrClusterUnreachable
	}
	if _, delivery := progressiveDeliveryDefinition(resource); delivery || resource == "secrets" {
		return fmt.Errorf("%w（集群响应：%s）", stable, apierrors.ReasonForError(err))
	}
	return fmt.Errorf("%w: %w", stable, err)
}
