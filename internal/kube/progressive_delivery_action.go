package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/distribution/reference"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/version"
)

type DeliveryChange struct {
	ResourceIdentity
	Reauthorize func(context.Context) error `json:"-"`
	Action      string                      `json:"action"`
	Container   string                      `json:"container"`
	Version     string                      `json:"version"`
}

func sameDeliveryImage(old, next string) bool {
	before, err := reference.ParseNormalizedNamed(old)
	if err != nil {
		return false
	}
	after, err := reference.ParseNormalizedNamed(next)
	if err != nil || before.Name() != after.Name() || before.String() == after.String() {
		return false
	}
	if _, ok := after.(reference.Digested); ok {
		return true
	}
	tag, ok := after.(reference.Tagged)
	return ok && tag.Tag() != "latest"
}

// 只按上游对象生成固定字段补丁，调用方不能传入路径、任意字段或替换发布策略。
func deliveryPatch(resource string, item *unstructured.Unstructured, input DeliveryChange) ([]byte, []string, error) {
	if !input.valid() || string(item.GetUID()) != input.UID || item.GetResourceVersion() != input.ResourceVersion {
		return nil, nil, ErrResourceConflict
	}
	view := progressiveDeliveryView(resource, item)
	ops := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": input.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": input.ResourceVersion},
	}
	var sub []string
	switch {
	case resource == "helmreleases" && input.Action == "version" && view["canChange"] == true && input.Container == "":
		if _, err := version.ParseSemantic(input.Version); err != nil || len(input.Version) > 128 || strings.TrimSpace(input.Version) != input.Version || input.Version == view["version"] {
			return nil, nil, ErrDeliveryVersion
		}
		ops = append(ops, map[string]any{"op": "add", "path": "/spec/chart/spec/version", "value": input.Version})
	case resource == "rollouts" && input.Action == "image" && view["canChange"] == true && input.Container != "":
		matched := -1
		containers, _, _ := unstructured.NestedSlice(item.Object, "spec", "template", "spec", "containers")
		for i, raw := range containers {
			c, _ := raw.(map[string]any)
			if c["name"] == input.Container {
				if matched >= 0 || len(input.Version) > 512 || !sameDeliveryImage(deliveryField(c, "image"), input.Version) {
					return nil, nil, ErrDeliveryVersion
				}
				matched = i
			}
		}
		if matched < 0 {
			return nil, nil, ErrDeliveryState
		}
		ops = append(ops, map[string]any{"op": "replace", "path": fmt.Sprintf("/spec/template/spec/containers/%d/image", matched), "value": input.Version})
	case resource == "rollouts" && input.Action == "promote" && view["canPromote"] == true && input.Version == "" && input.Container == "":
		// 只推进控制器登记的暂停点。未通过的分析、实验和人工挂起仍由集群处理。
		sub = []string{"status"}
		ops = append(ops, map[string]any{"op": "remove", "path": "/status/pauseConditions"})
	case resource == "rollouts" && input.Action == "abort" && view["canAbort"] == true && input.Version == "" && input.Container == "":
		sub = []string{"status"}
		ops = append(ops, map[string]any{"op": "add", "path": "/status/abort", "value": true})
	default:
		return nil, nil, ErrDeliveryState
	}
	raw, err := json.Marshal(ops)
	return raw, sub, err
}

func changeAccepted(item *unstructured.Unstructured, change DeliveryChange) bool {
	if item == nil || string(item.GetUID()) != change.UID {
		return false
	}
	switch change.Action {
	case "version":
		return deliveryField(item.Object, "spec", "chart", "spec", "version") == change.Version
	case "image":
		containers, _, _ := unstructured.NestedSlice(item.Object, "spec", "template", "spec", "containers")
		for _, raw := range containers {
			c, _ := raw.(map[string]any)
			if c["name"] == change.Container {
				return c["image"] == change.Version
			}
		}
	case "promote":
		conditions, _, _ := unstructured.NestedSlice(item.Object, "status", "pauseConditions")
		return len(conditions) == 0
	case "abort":
		return deliveryEnabled(item.Object, "status", "abort")
	}
	return false
}

func (s *Service) ChangeProgressiveDelivery(ctx context.Context, clusterID, resource, namespace, name string, input DeliveryChange, preview bool) (view map[string]any, err error) {
	defer func() {
		err = deliveryFailure(ctx, "progressive_delivery_change", clusterID, resource, namespace, name, err)
	}()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	def, err := s.deliveryScope(ctx, clusterID, resource, namespace)
	if err != nil {
		return nil, err
	}
	if len(validation.IsDNS1123Subdomain(name)) != 0 || !input.valid() {
		return nil, ErrInvalidResource
	}
	q, err := s.clusterQueries(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	read, _, err := authorizeResourceQuery(ctx, q, def, namespace, "read", false)
	if err != nil {
		return nil, err
	}
	write, _, err := authorizeResourceQuery(ctx, q, def, namespace, "update", false)
	if err != nil {
		return nil, err
	}
	client := q.dynamic.Resource(def.gvr()).Namespace(namespace)
	item, err := client.Get(read, name, metav1.GetOptions{})
	if err != nil {
		return nil, resourceError(resource, err)
	}
	if item.GetName() != name || item.GetNamespace() != namespace || item.GetKind() != def.Kind || item.GetAPIVersion() != def.APIVersion {
		return nil, ErrResourceConflict
	}
	patch, sub, err := deliveryPatch(resource, item, input)
	if err != nil {
		return nil, err
	}
	apply := func(dryRun []string) (*unstructured.Unstructured, error) {
		result, e := client.Patch(write, name, types.JSONPatchType, patch, metav1.PatchOptions{DryRun: dryRun, FieldManager: "edo"}, sub...)
		if e != nil {
			// JSON Patch 的版本测试不通过时，部分 API Server 返回 422。
			classified := resourceError(resource, e)
			if errors.Is(classified, ErrInvalidResource) {
				return nil, ErrDeliveryState
			}
			return nil, classified
		}
		if result.GetName() != name || result.GetNamespace() != namespace || !changeAccepted(result, input) {
			return nil, ErrDeliveryState
		}
		return result, nil
	}
	result, err := apply([]string{metav1.DryRunAll})
	if err != nil {
		return nil, err
	}
	if !preview {
		if input.Reauthorize != nil {
			if err = input.Reauthorize(ctx); err != nil {
				return nil, err
			}
		}
		if _, err = s.deliveryScope(ctx, clusterID, resource, namespace); err != nil {
			return nil, err
		}
		result, err = apply(nil)
		if err != nil {
			return nil, err
		}
	}
	return progressiveDeliveryView(resource, result), nil
}
