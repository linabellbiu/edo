package kube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func rolloutObject(strategy string) *unstructured.Unstructured {
	result := &unstructured.Unstructured{Object: operationTestDeployment("default")}
	result.SetAPIVersion("argoproj.io/v1alpha1")
	result.SetKind("Rollout")
	result.SetGeneration(3)
	spec := result.Object["spec"].(map[string]any)
	spec["strategy"] = map[string]any{strategy: map[string]any{"steps": []any{map[string]any{"pause": map[string]any{}}}, "activeService": "web-active"}}
	status := map[string]any{"observedGeneration": "3", "phase": "Paused", "currentStepIndex": int64(0), "currentPodHash": "next", "stableRS": "previous", "pauseConditions": []any{map[string]any{"reason": map[string]string{"blueGreen": "BlueGreenPause", "canary": "CanaryPauseStep"}[strategy]}}}
	result.Object["status"] = status
	return result
}
func TestProgressiveDeliveryMappedRolloutAndProtectedFields(t *testing.T) {
	permissions := []string{"kubernetes.rollout.read", "kubernetes.rollout.update"}
	rules := rbacRules(permissionSet(permissions), "default", false)
	if !mappedRuleAllows(rules, "argoproj.io", "rollouts", "patch") || !mappedRuleAllows(rules, "argoproj.io", "rollouts/status", "patch") || mappedRuleAllows(rules, "argoproj.io", "rollouts", "delete") || mappedRuleAllows(rules, "helm.toolkit.fluxcd.io", "helmreleases", "get") {
		t.Fatal("发布权限映射范围异常")
	}
	if _, ok := ResourceType("rollouts"); ok {
		t.Fatal("不得通过通用编辑器写发布对象")
	}
	for _, strategy := range []string{"blueGreen", "canary"} {
		t.Run(strategy, func(t *testing.T) {
			object := rolloutObject(strategy)
			body, _ := json.Marshal(object)
			var writes atomic.Int32
			s, id, ctx := mappedOperationService(t, permissions, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Impersonate-User") != "edo:project:operation-user:operation-policy" {
					t.Error("未沿用用户身份")
				}
				if r.Method == "GET" {
					_, _ = w.Write(body)
					return
				}
				if r.Method != "PATCH" || r.URL.Path != "/apis/argoproj.io/v1alpha1/namespaces/default/rollouts/web/status" {
					t.Errorf("发布路径或方法错误 %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				raw, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(raw), "/metadata/resourceVersion") || !strings.Contains(string(raw), "/metadata/uid") {
					t.Error("变更未锁定资源身份")
				}
				patch, err := jsonpatch.DecodePatch(raw)
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				result, err := patch.Apply(body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if r.URL.Query().Get("dryRun") == "" {
					writes.Add(1)
				}
				_, _ = w.Write(result)
			})
			input := DeliveryChange{ResourceIdentity: ResourceIdentity{UID: "deployment-uid", ResourceVersion: "1"}, Action: "promote"}
			if _, err := s.ChangeProgressiveDelivery(ctx, id, "rollouts", "foreign", "web", input, false); !errors.Is(err, ErrRBACForbidden) {
				t.Fatal("应阻止访问未授权命名空间", err)
			}
			input.Reauthorize = func(context.Context) error { return ErrRBACForbidden }
			if _, err := s.ChangeProgressiveDelivery(ctx, id, "rollouts", "default", "web", input, false); !errors.Is(err, ErrRBACForbidden) || writes.Load() != 0 {
				t.Fatal("预检后撤权仍触发变更", err)
			}
			input.Reauthorize = nil
			result, err := s.ChangeProgressiveDelivery(ctx, id, "rollouts", "default", "web", input, false)
			if err != nil || writes.Load() != 1 || result["canPromote"] != false {
				t.Fatal("发布推进失败", result, err)
			}
			encoded, _ := json.Marshal(result)
			if strings.Contains(string(encoded), "do-not-leak") {
				t.Fatal("配置明文泄漏")
			}
			input.Action = "abort"
			if _, err = s.ChangeProgressiveDelivery(ctx, id, "rollouts", "default", "web", input, false); err != nil || writes.Load() != 2 {
				t.Fatal("终止发布失败", err)
			}
			status := object.Object["status"].(map[string]any)
			status["pauseConditions"] = []any{map[string]any{"reason": "InconclusiveAnalysisRun"}}
			input.Action = "promote"
			if _, _, err = deliveryPatch("rollouts", object, input); !errors.Is(err, ErrDeliveryState) {
				t.Fatal("不应跳过分析", err)
			}
			status["phase"] = "Healthy"
			delete(status, "pauseConditions")
			input.Action = "image"
			input.Container = "app"
			input.Version = "private-image:v2"
			if _, _, err = deliveryPatch("rollouts", object, input); err != nil {
				t.Fatal(err)
			}
			input.Version = "other-image:v1"
			if _, _, err = deliveryPatch("rollouts", object, input); !errors.Is(err, ErrDeliveryVersion) {
				t.Fatal("不得替换镜像仓库", err)
			}
		})
	}
}

func TestProgressiveDeliveryInventoryAndUnsafeHelmTargets(t *testing.T) {
	if _, ok := ResourceType("helmreleases"); ok {
		t.Fatal("通用资源接口不允许读取 Helm 配置")
	}
	helm, _ := progressiveDeliveryDefinition("helmreleases")
	collection := &inventoryCollection{signatures: make(map[string][32]byte)}
	target := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": helm.APIVersion, "kind": helm.Kind,
		"metadata": map[string]any{"generation": int64(2), "namespace": "team", "name": "release", "annotations": map[string]any{"private": "secret-marker"}},
		"spec":     map[string]any{"chart": map[string]any{"spec": map[string]any{"chart": "demo", "sourceRef": map[string]any{"name": "app", "kind": "HelmRepository"}}}, "values": map[string]any{"password": "secret-marker"}},
		"status":   map[string]any{"observedGeneration": int64(2), "conditions": []any{map[string]any{"type": "Ready", "status": "True", "message": "secret-marker"}}},
	}}
	if err := collection.add(helm, target); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(collection.items)
	if strings.Contains(string(raw), "secret-marker") || collection.items[0].Object["canChange"] != true {
		t.Fatal("快照保留了秘密或缺少版本变更能力")
	}
	for key, value := range map[string]any{"targetNamespace": "other", "storageNamespace": "other", "kubeConfig": map[string]any{"secretRef": "external"}, "suspend": true} {
		copy := target.DeepCopy()
		if err := unstructured.SetNestedField(copy.Object, value, "spec", key); err != nil {
			t.Fatal(err)
		}
		if progressiveDeliveryView("helmreleases", copy)["canChange"] == true {
			t.Fatalf("不能更新 %s 受限的目标", key)
		}
	}
}
