package kube

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"edo/internal/model"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// 后台沿用集群的有界清单，页面仅复核当前访问者对汇总来源的读取权限。
func (s *Service) deploymentUsage(ctx context.Context, q *clusterQueries, deployment *appsv1.Deployment, state *RuntimeState) {
	namespace := deployment.Namespace
	pods, _ := ResourceType("pods")
	definitions := [...]ResourceDefinition{inventoryReplicaSets, pods, inventoryMetricDefinition("pods")}
	if !internalClusterAccess(ctx) {
		auth := q.authorization
		if !auth.identityBound() || !auth.enforced() && !auth.Administrator && !slices.Contains(auth.Permissions[""], resourcePermissionCode(pods, "read")) {
			return
		}
		var checks []authorizationv1.ResourceAttributes
		for _, def := range definitions {
			if !auth.permitsResourceOperation(def, namespace, "read", true) {
				return
			}
			checks = append(checks, inventoryAttributes(def, namespace, "", "list"))
		}
		state.UsageReadable = s.reviewCachedAuthorization(ctx, q, checks) == nil
		return
	}
	// 指标失败不改变工作负载状态的时间和新鲜度。
	request := context.WithValue(ctx, inventoryReadKey{}, &inventoryReadInfo{})
	var collections [len(definitions)][]unstructured.Unstructured
	for i, def := range definitions {
		collection, err := s.inventory.collection(request, q, def, namespace)
		if err != nil {
			state.UsagePending = errors.Is(err, ErrInventoryPending)
			return
		}
		// 清单按命名空间和名称排序，直接使用只读区间，避免复制整个集群。
		first, _ := slices.BinarySearchFunc(collection.items, namespace, func(item unstructured.Unstructured, ns string) int {
			return compareInventoryKey(item.GetNamespace(), "", ns, "")
		})
		end := first
		for end < len(collection.items) && collection.items[end].GetNamespace() == namespace {
			end++
		}
		collections[i] = collection.items[first:end]
	}
	if _, stale := InventoryReadStatus(request); !stale {
		state.UsageSample = aggregateDeploymentUsage(deployment, collections[0], collections[1], collections[2])
	}
}

// 同名或同标签的其他工作负载不能混入统计。滚动更新期间包含所有仍在运行的所属 Pod。
func aggregateDeploymentUsage(deployment *appsv1.Deployment, replicas, pods, metrics []unstructured.Unstructured) model.RuntimeUsageSample {
	owners := make(map[types.UID]bool)
	for i := range replicas {
		rs := &replicas[i]
		owner := metav1.GetControllerOf(rs)
		if owner != nil && owner.Kind == "Deployment" && owner.UID == deployment.UID && rs.GetUID() != "" {
			owners[rs.GetUID()] = true
		}
	}
	var total model.RuntimeUsageSample
	var counted int32
	for i := range pods {
		pod := &pods[i]
		owner := metav1.GetControllerOf(pod)
		if owner == nil || owner.Kind != "ReplicaSet" || !owners[owner.UID] {
			continue
		}
		phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase")
		if phase != "Running" {
			continue
		}
		index, found := slices.BinarySearchFunc(metrics, pod.GetName(), func(item unstructured.Unstructured, name string) int {
			return compareInventoryKey(item.GetNamespace(), item.GetName(), deployment.Namespace, name)
		})
		if !found || pod.GetUID() == "" || !addPodUsage(&total, pod, &metrics[index]) {
			return model.RuntimeUsageSample{}
		}
		counted++
	}
	if counted < deployment.Status.ReadyReplicas {
		return model.RuntimeUsageSample{}
	}
	return total
}

func addPodUsage(total *model.RuntimeUsageSample, pod, metrics *unstructured.Unstructured) bool {
	// 与 Pod 详情共用 UID、创建时间、采样时效和 Quantity 校验。
	var result ResourceDiagnostics
	setPodContainerMetrics(pod, metrics, nil, &result)
	at, err := time.Parse(time.RFC3339Nano, result.MetricsAt)
	rows, _, _ := unstructured.NestedSlice(metrics.Object, "containers")
	if err != nil || len(result.Containers) == 0 || len(result.Containers) != len(rows) {
		return false
	}
	seen := make(map[string]bool, len(result.Containers))
	for _, usage := range result.Containers {
		if seen[usage.Name] || *usage.Memory >= float64(math.MaxUint64-total.MemoryBytes) {
			return false
		}
		seen[usage.Name] = true
		total.CPUMillicores += *usage.CPU * 1000
		total.MemoryBytes += uint64(*usage.Memory)
	}
	containers, _, _ := unstructured.NestedSlice(pod.Object, "spec", "containers")
	for _, item := range containers {
		container, _ := item.(map[string]any)
		name, _ := container["name"].(string)
		if !seen[name] {
			return false
		}
	}
	if total.At.IsZero() || at.Before(total.At) {
		total.At = at.UTC()
	}
	return len(containers) > 0
}
