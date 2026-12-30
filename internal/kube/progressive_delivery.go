package kube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"edo/internal/database"
	"edo/internal/infrastructure"
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

// 不注册到通用资源编辑器，防止从 YAML 读到 Helm values，或绕过专用变更校验。
var progressiveDeliveryDefinitions = []ResourceDefinition{
	{Resource: "helmreleases", Kind: "HelmRelease", APIVersion: "helm.toolkit.fluxcd.io/v2", Namespaced: true, Permission: "kubernetes.helm"},
	{Resource: "rollouts", Kind: "Rollout", APIVersion: "argoproj.io/v1alpha1", Namespaced: true, Permission: "kubernetes.rollout"},
}

var (
	ErrDeliveryController = errors.New("集群未提供所选发布资源，请检查 Flux 或 Argo Rollouts 控制器")
	ErrDeliveryState      = errors.New("当前发布状态或配置不支持此操作，请刷新后核对")
	ErrDeliveryVersion    = errors.New("请指定不同的 Chart 完整版本号或同一镜像仓库的明确标签或摘要")
)

func progressiveDeliveryDefinition(resource string) (ResourceDefinition, bool) {
	for _, def := range progressiveDeliveryDefinitions {
		if def.Resource == resource {
			return def, true
		}
	}
	return ResourceDefinition{}, false
}

func deliveryField(obj map[string]any, path ...string) string {
	v, _, _ := unstructured.NestedString(obj, path...)
	return v
}

func deliveryPresent(obj map[string]any, path ...string) bool {
	v, ok, _ := unstructured.NestedFieldNoCopy(obj, path...)
	return ok && v != nil
}

func deliveryEnabled(obj map[string]any, path ...string) bool {
	v, _, _ := unstructured.NestedBool(obj, path...)
	return v
}

// 快照在采集时即裁剪为白名单字段，排除注解、环境变量、凭据和控制器诊断原文。
func progressiveDeliveryView(resource string, item *unstructured.Unstructured) map[string]any {
	obj := item.Object
	view := map[string]any{
		"metadata": map[string]any{"name": item.GetName(), "namespace": item.GetNamespace(), "uid": string(item.GetUID()), "resourceVersion": item.GetResourceVersion(), "generation": item.GetGeneration()},
		"kind":     item.GetKind(), "apiVersion": item.GetAPIVersion(),
	}
	observed, _, _ := unstructured.NestedFieldNoCopy(obj, "status", "observedGeneration")
	current := item.GetGeneration() > 0 && fmt.Sprint(observed) == strconv.FormatInt(item.GetGeneration(), 10) && item.GetDeletionTimestamp() == nil
	view["current"] = current
	if resource == "helmreleases" {
		chart, _, _ := unstructured.NestedMap(obj, "spec", "chart", "spec")
		view["chart"] = deliveryField(chart, "chart")
		view["version"] = deliveryField(chart, "version")
		view["repository"] = deliveryField(chart, "sourceRef", "name")
		view["attempted"] = deliveryField(obj, "status", "lastAttemptedRevision")
		history, _, _ := unstructured.NestedSlice(obj, "status", "history")
		versions := []any{}
		for _, row := range history {
			h, _ := row.(map[string]any)
			if v := deliveryField(h, "chartVersion"); v != "" {
				versions = append(versions, map[string]any{"version": v, "status": deliveryField(h, "status")})
			}
			if len(versions) == 10 {
				break
			}
		}
		view["history"] = versions
		conditions, _, _ := unstructured.NestedSlice(obj, "status", "conditions")
		phase := "Unknown"
		for _, condition := range conditions {
			c, _ := condition.(map[string]any)
			if c["type"] == "Ready" {
				switch c["status"] {
				case "True":
					phase = "Ready"
				case "False":
					phase = "Failed"
				}
			}
		}
		if !current {
			phase = "Progressing"
		}
		if deliveryEnabled(obj, "spec", "suspend") {
			phase = "Suspended"
		}
		view["phase"] = phase
		same := func(ns string) bool { return ns == "" || ns == item.GetNamespace() }
		view["canChange"] = current && (phase == "Ready" || phase == "Failed") && deliveryField(chart, "sourceRef", "kind") == "HelmRepository" && deliveryField(chart, "sourceRef", "name") != "" && deliveryField(chart, "chart") != "" && same(deliveryField(chart, "sourceRef", "namespace")) && same(deliveryField(obj, "spec", "targetNamespace")) && same(deliveryField(obj, "spec", "storageNamespace")) && !deliveryPresent(obj, "spec", "kubeConfig") && !deliveryPresent(obj, "spec", "chartRef")
		return view
	}

	containers, _, _ := unstructured.NestedSlice(obj, "spec", "template", "spec", "containers")
	images := []any{}
	for _, raw := range containers {
		c, _ := raw.(map[string]any)
		images = append(images, map[string]any{"name": deliveryField(c, "name"), "image": deliveryField(c, "image")})
	}
	view["containers"] = images
	phase := deliveryField(obj, "status", "phase")
	if !current {
		phase = "Progressing"
	}
	view["phase"] = phase
	view["stable"] = deliveryField(obj, "status", "stableRS")
	view["candidate"] = deliveryField(obj, "status", "currentPodHash")
	blue := deliveryPresent(obj, "spec", "strategy", "blueGreen")
	canary := deliveryPresent(obj, "spec", "strategy", "canary")
	pauseReason := ""
	if blue && !canary {
		view["strategy"] = "blueGreen"
		view["activeService"] = deliveryField(obj, "spec", "strategy", "blueGreen", "activeService")
		view["previewService"] = deliveryField(obj, "spec", "strategy", "blueGreen", "previewService")
		pauseReason = "BlueGreenPause"
	}
	if canary && !blue {
		view["strategy"] = "canary"
		view["stableService"] = deliveryField(obj, "spec", "strategy", "canary", "stableService")
		view["canaryService"] = deliveryField(obj, "spec", "strategy", "canary", "canaryService")
		steps, _, _ := unstructured.NestedSlice(obj, "spec", "strategy", "canary", "steps")
		index, _, _ := unstructured.NestedInt64(obj, "status", "currentStepIndex")
		view["step"] = index
		view["steps"] = int64(len(steps))
		if index >= 0 && index < int64(len(steps)) {
			step, _ := steps[index].(map[string]any)
			if deliveryPresent(step, "pause") {
				pauseReason = "CanaryPauseStep"
			}
		}
		if weight, ok, _ := unstructured.NestedInt64(obj, "status", "canary", "weights", "canary", "weight"); ok {
			view["weight"] = weight
		}
	}
	allowed := current && blue != canary && !deliveryPresent(obj, "spec", "workloadRef") && !deliveryEnabled(obj, "spec", "paused")
	paused, _, _ := unstructured.NestedSlice(obj, "status", "pauseConditions")
	pause := ""
	if len(paused) == 1 {
		c, _ := paused[0].(map[string]any)
		pause = deliveryField(c, "reason")
	}
	view["canChange"] = allowed && (phase == "Healthy" || phase == "Degraded") && len(images) > 0
	view["canPromote"] = allowed && phase == "Paused" && pauseReason != "" && pause == pauseReason && !deliveryEnabled(obj, "status", "abort")
	view["canAbort"] = allowed && (phase == "Progressing" || phase == "Paused") && view["stable"] != "" && view["stable"] != view["candidate"] && !deliveryEnabled(obj, "status", "abort")
	return view
}

func (s *Service) deliveryScope(ctx context.Context, clusterID, resource, namespace string) (ResourceDefinition, error) {
	def, ok := progressiveDeliveryDefinition(resource)
	scope, present := database.DepartmentScopeFromContext(ctx)
	if !ok || !present || scope.ProjectID == "" || scope.UserID == "" || clusterID == "" || len(validation.IsDNS1123Label(namespace)) != 0 {
		return def, ErrInvalidResource
	}
	if err := infrastructure.RequireCluster(s.db, ctx, scope.ProjectID, scope.UserID, clusterID, namespace); err != nil {
		return def, err
	}
	return def, nil
}

func deliveryFailure(ctx context.Context, operation, clusterID, resource, namespace, name string, err error) error {
	if err == nil {
		return nil
	}
	// 上游拒绝可能回显对象正文，仅记录结构化原因。
	safe := err
	if reason := apierrors.ReasonForError(err); reason != metav1.StatusReasonUnknown {
		safe = errors.New(string(reason))
	}
	slog.WarnContext(ctx, "检查集群发布资源失败", "operation", operation, "cluster_id", clusterID, "resource", resource, "namespace", namespace, "name", name, "err", safe)
	return err
}

// 发布资源订阅与列表使用相同的项目和命名空间授权。心跳不携带业务变化，不触发原生鉴权请求。
func (s *Service) AuthorizeDeliveryWatch(ctx context.Context, clusterID, resource, namespace string, change bool) (err error) {
	defer func() {
		err = deliveryFailure(ctx, "progressive_delivery_watch", clusterID, resource, namespace, "", err)
	}()
	def, err := s.deliveryScope(ctx, clusterID, resource, namespace)
	if err != nil || !change {
		return err
	}
	q, err := s.clusterQueries(ctx, clusterID)
	if err != nil {
		return err
	}
	if _, _, err = authorizeResourceQuery(ctx, q, def, namespace, "read", true); err != nil {
		return err
	}
	return s.reviewCachedAuthorization(ctx, q, []authorizationv1.ResourceAttributes{inventoryAttributes(def, namespace, "", "list")})
}

func (s *Service) ListProgressiveDelivery(ctx context.Context, clusterID, resource, namespace, continuation string) (out *ResourceList, err error) {
	defer func() {
		err = deliveryFailure(ctx, "progressive_delivery_list", clusterID, resource, namespace, "", err)
	}()
	def, err := s.deliveryScope(ctx, clusterID, resource, namespace)
	if err != nil {
		return nil, err
	}
	if len(continuation) > 16384 {
		return nil, ErrInvalidResource
	}
	list, err := s.listObservedResources(ctx, clusterID, def, namespace, metav1.ListOptions{Limit: 100, Continue: continuation})
	if err != nil {
		if errors.Is(err, ErrResourceNotFound) || apierrors.IsNotFound(err) {
			return nil, ErrDeliveryController
		}
		return nil, resourceError(resource, err)
	}
	result := &ResourceList{Items: []map[string]any{}, Continue: list.GetContinue()}
	for i := range list.Items {
		item := &list.Items[i]
		if item.GetNamespace() != namespace {
			continue
		}
		if s.inventoryRead(ctx) {
			result.Items = append(result.Items, item.Object)
		} else {
			result.Items = append(result.Items, progressiveDeliveryView(resource, item))
		}
	}
	return result, nil
}
