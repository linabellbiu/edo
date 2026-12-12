package kube

import (
	"context"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestDeploymentUsageRequiresCompletePodOwnership(t *testing.T) {
	at := time.Now().UTC().Add(-time.Second)
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", UID: "live"}, Status: appsv1.DeploymentStatus{ReadyReplicas: 2}}
	child := func(kind, owner, id string) unstructured.Unstructured {
		return unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{"name": id, "namespace": "demo", "uid": id, "ownerReferences": []any{map[string]any{"kind": kind, "controller": true, "uid": owner}}},
			"spec":     map[string]any{"containers": []any{map[string]any{"name": "app"}, map[string]any{"name": "sidecar"}}},
			"status":   map[string]any{"phase": "Running"},
		}}
	}
	metric := func(id string, stamp time.Time) unstructured.Unstructured {
		return unstructured.Unstructured{Object: map[string]any{
			"metadata":  map[string]any{"name": id, "namespace": "demo", "uid": id},
			"timestamp": stamp.Format(time.RFC3339Nano),
			"containers": []any{
				map[string]any{"name": "app", "usage": map[string]any{"cpu": "100m", "memory": "10Mi"}},
				map[string]any{"name": "sidecar", "usage": map[string]any{"cpu": "500000n", "memory": "2Mi"}},
			},
		}}
	}
	sets := []unstructured.Unstructured{child("Deployment", "old", "foreign"), child("Deployment", "live", "v1"), child("Deployment", "live", "v2")}
	pods := []unstructured.Unstructured{child("ReplicaSet", "v1", "a"), child("ReplicaSet", "v2", "b"), child("ReplicaSet", "foreign", "c")}
	metrics := []unstructured.Unstructured{metric("a", at), metric("b", at.Add(time.Second)), metric("c", at)}
	point := aggregateDeploymentUsage(deployment, sets, pods, metrics)
	if !point.At.Equal(at) || point.CPUMillicores != 201 || point.MemoryBytes != 24<<20 {
		t.Fatalf("滚动更新时应仅汇总所属副本集的两组容器: %+v", point)
	}
	for name, change := range map[string]func([]unstructured.Unstructured){
		"旧 Pod": func(rows []unstructured.Unstructured) { rows[0].SetUID("old") },
		"样本过期":  func(rows []unstructured.Unstructured) { rows[0] = metric("a", at.Add(-time.Hour)) },
		"容器缺测": func(rows []unstructured.Unstructured) {
			rows[0].Object["containers"] = rows[0].Object["containers"].([]any)[:1]
		},
		"重复容器": func(rows []unstructured.Unstructured) {
			rows[0].Object["containers"].([]any)[1].(map[string]any)["name"] = "app"
		},
		"非法用量": func(rows []unstructured.Unstructured) {
			rows[0].Object["containers"].([]any)[0].(map[string]any)["usage"] = map[string]any{"cpu": "-3m", "memory": "1Mi"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows := []unstructured.Unstructured{*metrics[0].DeepCopy(), metrics[1]}
			change(rows)
			if got := aggregateDeploymentUsage(deployment, sets, pods, rows); !got.At.IsZero() {
				t.Fatalf("不完整样本出现在趋势中: %+v", got)
			}
		})
	}
	if got := aggregateDeploymentUsage(deployment, sets, pods, metrics[:1]); !got.At.IsZero() {
		t.Fatalf("缺少副本样本时不应缩小统计范围: %+v", got)
	}
}

func TestDeploymentUsageAuthorization(t *testing.T) {
	service := &Service{}
	auth := &clusterAuthorization{CacheKey: "actor", Version: "v1", Permissions: map[string][]string{"": {"kubernetes.workload.read"}}}
	query := &clusterQueries{authorization: auth}
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "demo"}}
	check := func(allowed bool) {
		t.Helper()
		var state RuntimeState
		service.deploymentUsage(context.Background(), query, deployment, &state)
		if state.UsageReadable != allowed || !state.UsageSample.At.IsZero() {
			t.Fatalf("展示请求授权错误或自行采集了指标: %+v", state)
		}
	}
	check(true)
	delete(auth.Permissions, "")
	check(false)
	auth.Administrator = true
	check(true)
	auth.Administrator = false
	auth.Enforced = true
	auth.Permissions["other"] = []string{"kubernetes.workload.read"}
	check(false)
	query.authorization = nil
	check(false)
}
