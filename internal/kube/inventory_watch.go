package kube

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"

	"edo/internal/access"
)

// 一个状态连接只注册一个通知通道，不占用集群客户端、原生 Watch 或逐集群协程。
// 页面只声明要观察的对象。空列表只关心增删，拒绝缺省的全量对象范围。
type InventoryWatch struct {
	service *Service
	signal  chan struct{}
	windows map[string]*inventoryWindow
	pending map[inventoryHit]struct{}
}

type inventoryWindow struct {
	Cluster    string              `json:"cluster"`
	Namespaces []string            `json:"namespaces"`
	Resources  map[string][]string `json:"resources"`
	View       string              `json:"view,omitempty"`
	id         string
	selected   map[string]bool
}

type inventoryHit struct {
	window    *inventoryWindow
	key       inventoryCollectionKey
	def       ResourceDefinition
	namespace string
}

func (s *Service) NewInventoryWatch() *InventoryWatch {
	return &InventoryWatch{service: s, signal: make(chan struct{}, 1), windows: map[string]*inventoryWindow{}, pending: map[inventoryHit]struct{}{}}
}

func (w *InventoryWatch) Changed() <-chan struct{} { return w.signal }

// 根据当前订阅的种类取权限集合。一个连接内相同权限只需核验一次。
func (w *InventoryWatch) PendingPermissions() map[string]bool {
	permissions := map[string]bool{}
	for _, window := range w.windows {
		for resource := range window.Resources {
			switch resource {
			case "namespaces":
				// 工作区内能读取任一类资源的成员可浏览其已授权命名空间。
				for _, code := range ResourceReadPermissions() {
					permissions[code] = false
				}
			case "replicasets", "events":
				permissions[inventoryReplicaSets.Permission+".read"] = false
			case "endpointslices":
				permissions[inventoryEndpointSlices.Permission+".read"] = false
			default:
				if def, ok := progressiveDeliveryDefinition(resource); ok {
					permissions[def.Permission+".read"] = true
				} else if def, ok := ResourceType(resource); ok {
					permissions[def.Permission+".read"] = false
				}
			}
		}
	}
	return permissions
}

func parseInventoryWindow(id string) *inventoryWindow {
	var item inventoryWindow
	if json.Unmarshal([]byte(id), &item) != nil || !validInventoryCluster(item.Cluster) || len(item.Namespaces) == 0 || len(item.Resources) == 0 {
		return nil
	}
	if item.View != "" && item.View != "overview" && item.View != "topology" && item.View != "related" {
		return nil
	}
	item.id = id
	item.selected = make(map[string]bool, len(item.Namespaces))
	for _, ns := range item.Namespaces {
		if ns == "*" && len(item.Namespaces) != 1 || ns != "*" && len(validation.IsDNS1123Label(ns)) != 0 {
			return nil
		}
		item.selected[ns] = true
	}
	for kind, names := range item.Resources {
		if names == nil {
			return nil
		}
		if _, delivery := progressiveDeliveryDefinition(kind); delivery {
			if len(item.Resources) != 1 || len(item.Namespaces) != 1 || item.selected["*"] {
				return nil
			}
		} else if _, ok := ResourceType(kind); !ok && kind != "replicasets" && kind != "events" && kind != "endpointslices" {
			return nil
		}
		for _, key := range names {
			ns, name, ok := strings.Cut(key, "/")
			if !ok || name == "" || strings.Contains(name, "/") || ns != "" && !item.selected[ns] && !item.selected["*"] {
				return nil
			}
		}
	}
	return &item
}

func validInventoryCluster(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

// 与快照提交共用锁，替换时保留未变范围中已到达的失效信号。未选中的对象不产生通知。
func (w *InventoryWatch) Replace(ids map[string]bool) {
	if w.service == nil || w.service.inventory == nil {
		return
	}
	next := make(map[string]*inventoryWindow, len(ids))
	for id := range ids {
		if item := w.windows[id]; item != nil {
			next[id] = item
		} else if item := parseInventoryWindow(id); item != nil {
			next[id] = item
		}
	}
	if maps.Equal(next, w.windows) {
		return
	}
	cache := w.service.inventory
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.windows == nil {
		cache.windows = map[string]map[*InventoryWatch][]*inventoryWindow{}
	}
	for _, item := range w.windows {
		delete(cache.windows[item.Cluster], w)
		if len(cache.windows[item.Cluster]) == 0 {
			delete(cache.windows, item.Cluster)
		}
	}
	for _, item := range next {
		if cache.windows[item.Cluster] == nil {
			cache.windows[item.Cluster] = map[*InventoryWatch][]*inventoryWindow{}
		}
		group := cache.windows[item.Cluster]
		group[w] = append(group[w], item)
	}
	for hit := range w.pending {
		if next[hit.window.id] != hit.window {
			delete(w.pending, hit)
		}
	}
	w.windows = next
}

func inventoryItem(items []unstructured.Unstructured, ns, name string) *unstructured.Unstructured {
	i, ok := slices.BinarySearchFunc(items, name, func(item unstructured.Unstructured, _ string) int {
		return compareInventoryKey(item.GetNamespace(), item.GetName(), ns, name)
	})
	if !ok {
		return nil
	}
	return &items[i]
}

// 快照已按命名空间和名称排序。结构变化按命名空间只计算一次，普通更新仅比较页面中的对象。
// 指标和资源使用同一名称定位，指标不一定携带 UID。
func inventoryMembership(before, after *inventoryCollection, def ResourceDefinition, view string) map[string]bool {
	result := map[string]bool{}
	mark := func(item unstructured.Unstructured) {
		if def.Resource == "namespaces" {
			result[item.GetName()] = true
		} else {
			result[item.GetNamespace()] = true
		}
	}
	a, b := before.items, after.items
	for i, j := 0, 0; i < len(a) || j < len(b); {
		if i >= len(a) {
			mark(b[j])
			j++
			continue
		}
		if j >= len(b) {
			mark(a[i])
			i++
			continue
		}
		order := compareInventoryKey(a[i].GetNamespace(), a[i].GetName(), b[j].GetNamespace(), b[j].GetName())
		if order < 0 {
			mark(a[i])
			i++
		} else if order > 0 {
			mark(b[j])
			j++
		} else {
			if a[i].GetUID() != b[j].GetUID() || view != "" && inventorySummaryChanged(a[i], b[j], def, view) {
				mark(b[j])
			}
			i++
			j++
		}
	}
	return result
}

// 概览只观察 Pod 阶段和节点用量，拓扑只统计调度到各节点的 Pod 数量。
// 对象版本、指标时间戳和心跳变化不影响这两个统计值。
func inventorySummaryChanged(before, after unstructured.Unstructured, def ResourceDefinition, view string) bool {
	changed := func(path ...string) bool {
		a, _, _ := unstructured.NestedFieldNoCopy(before.Object, path...)
		b, _, _ := unstructured.NestedFieldNoCopy(after.Object, path...)
		return !reflect.DeepEqual(a, b)
	}
	if view == "related" {
		switch def.Resource {
		case "pods":
			return changed("metadata", "labels") || changed("metadata", "ownerReferences") || changed("spec", "nodeName")
		case "jobs", "replicasets":
			return changed("metadata", "ownerReferences")
		case "services":
			return changed("spec", "selector") || changed("spec", "type")
		default:
			return false
		}
	}
	switch def.Resource {
	case "pods":
		if view == "topology" {
			return changed("spec", "nodeName")
		}
		return changed("status", "phase") || (before.GetDeletionTimestamp() != nil) != (after.GetDeletionTimestamp() != nil)
	case "nodes":
		if def.APIVersion == inventoryMetricsVersion {
			return changed("usage", "cpu") || changed("usage", "memory")
		}
		if view == "topology" {
			return !reflect.DeepEqual(before.Object, after.Object)
		}
		return changed("status", "allocatable", "cpu") || changed("status", "allocatable", "memory")
	default:
		return false
	}
}

func (cache *resourceInventory) notifyWindows(key inventoryCollectionKey, def ResourceDefinition, before, after *inventoryCollection, changed map[string]bool, status bool) {
	membershipByView := map[string]map[string]bool{}
	for watch, windows := range cache.windows[key.cluster] {
		for _, window := range windows {
			names, ok := window.Resources[def.Resource]
			if !ok {
				continue
			}
			if (window.View == "overview" || window.View == "topology") && def.Resource == "pods" && def.APIVersion == inventoryMetricsVersion {
				continue
			}
			mark := func(ns string) {
				if def.Namespaced && ns != "" && !window.selected["*"] && !window.selected[ns] {
					return
				}
				watch.pending[inventoryHit{window, key, def, ns}] = struct{}{}
				select {
				case watch.signal <- struct{}{}:
				default:
				}
			}
			if status || before == nil || after == nil {
				mark(key.namespace)
				continue
			}
			membership := membershipByView[window.View]
			if membership == nil {
				membership = inventoryMembership(before, after, def, window.View)
				membershipByView[window.View] = membership
			}
			for ns := range membership {
				mark(ns)
			}
			for _, row := range names {
				ns, name, _ := strings.Cut(row, "/")
				identity := ns
				if def.Resource == "namespaces" {
					identity = name
				}
				if membership[identity] || !changed[identity] {
					continue
				}
				a, b := inventoryItem(before.items, ns, name), inventoryItem(after.items, ns, name)
				if a != nil && b != nil && !reflect.DeepEqual(a.Object, b.Object) {
					mark(identity)
				}
			}
		}
	}
}

// 只在有实际命中时按批复核当前部门、角色、集群版本和身份。选择器本身不能授予权限。
// 结果只含订阅标识和资源种类，不携带变更对象、凭据、命名空间或其他用户的标识。
func (w *InventoryWatch) Take(platform, project context.Context, allowed map[string]bool) map[string][]string {
	result := map[string][]string{}
	if w.service == nil || w.service.inventory == nil {
		return result
	}
	cache := w.service.inventory
	cache.mu.Lock()
	batch := w.pending
	w.pending = map[inventoryHit]struct{}{}
	cache.mu.Unlock()
	add := func(hit inventoryHit) {
		id, kind := hit.window.id, hit.def.Resource
		if !slices.Contains(result[id], kind) {
			result[id] = append(result[id], kind)
		}
	}
	var ids []string
	grouped := map[string][]inventoryHit{}
	platform, project = WithInventoryRead(platform), WithInventoryRead(project)
	for hit := range batch {
		id := hit.key.cluster
		if !allowed[hit.def.Permission+".read"] && hit.def.Resource != "namespaces" {
			continue
		}
		if _, ok := progressiveDeliveryDefinition(hit.def.Resource); ok {
			if slices.Contains(result[hit.window.id], hit.def.Resource) {
				continue
			}
			ns := hit.window.Namespaces[0]
			if w.service.AuthorizeDeliveryWatch(project, id, hit.def.Resource, ns, true) != nil {
				continue
			}
			q, err := w.service.clusterQueries(project, id)
			if err == nil && hit.sameSource(q.connectionVersion, q.authorization) {
				add(hit)
			}
			continue
		}
		if len(grouped[id]) == 0 {
			ids = append(ids, id)
		}
		grouped[id] = append(grouped[id], hit)
	}
	for chunk := range slices.Chunk(ids, 500) {
		var perms map[string]bool
		clusters, grants, err := w.service.loadAuthorizedClusters(platform, chunk, func(fresh *access.FreshProjectAuthorization) bool {
			perms = map[string]bool{}
			for _, code := range ResourceReadPermissions() {
				if allowed[code] && fresh.Permissions[code] {
					perms[code] = true
				}
			}
			return len(perms) > 0
		})
		if err != nil {
			continue
		}
		for i := range clusters {
			cluster := &clusters[i]
			grant, ok := grants[cluster.ID]
			if !ok || grant.err != nil || !cluster.IsActive {
				continue
			}
			version := clusterQueryVersion(cluster)
			for _, hit := range grouped[cluster.ID] {
				if slices.Contains(result[hit.window.id], hit.def.Resource) || !hit.sameSource(version, grant.authorization) || !hit.permitted(perms, grant.authorization) {
					continue
				}
				if grant.authorization.enforced() && !w.service.mayReadInventoryHit(platform, hit, grant.authorization) {
					continue
				}
				add(hit)
			}
		}
	}
	return result
}

func (hit inventoryHit) sameSource(version [32]byte, auth *clusterAuthorization) bool {
	return hit.key.version == version && (hit.key.principal == "" || auth.enforced() && hit.key.principal == auth.Principal)
}

func (hit inventoryHit) permitted(perms map[string]bool, auth *clusterAuthorization) bool {
	if hit.def.Resource != "namespaces" && !perms[hit.def.Permission+".read"] {
		return false
	}
	if hit.def.Namespaced && hit.namespace == "" && auth.enforced() {
		return len(watchedNamespaces(auth, hit.def, hit.window.selected)) > 0
	}
	return auth.permitsResourceOperation(hit.def, hit.namespace, "read", false)
}

func (s *Service) mayReadInventoryHit(ctx context.Context, hit inventoryHit, auth *clusterAuthorization) bool {
	q, err := s.clusterQueries(ctx, hit.key.cluster)
	if err != nil || !hit.sameSource(q.connectionVersion, q.authorization) || authorizationFingerprint(auth) != authorizationFingerprint(q.authorization) {
		return false
	}
	def, ns := hit.def, hit.namespace
	checks := []authorizationv1.ResourceAttributes{inventoryAttributes(def, ns, "", "list")}
	if def.Resource == "namespaces" {
		if auth.has("", "kubernetes.config.read") {
			checks = []authorizationv1.ResourceAttributes{inventoryAttributes(def, "", "", "list")}
		} else {
			if ns == "" {
				if len(auth.Namespaces) == 0 {
					return false
				}
				ns = auth.Namespaces[0]
			}
			checks = []authorizationv1.ResourceAttributes{inventoryAttributes(def, "", ns, "get")}
		}
	} else if def.Namespaced && ns == "" {
		checks = nil
		for _, name := range watchedNamespaces(auth, def, hit.window.selected) {
			checks = append(checks, inventoryAttributes(def, name, "", "list"))
		}
	}
	return len(checks) > 0 && s.reviewCachedAuthorization(ctx, q, checks) == nil
}
