package kube

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilversion "k8s.io/apimachinery/pkg/util/version"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"edo/internal/cache"
	"edo/internal/database"
	"edo/internal/hostidentity"
	"edo/internal/model"
)

var ErrTopologyIncomplete = errors.New("无法读取完整节点拓扑，请稍后重试")

type TopologyResource struct {
	Capacity    *float64 `json:"capacity"`
	Allocatable *float64 `json:"allocatable"`
	Used        *float64 `json:"used"`
}

type TopologyPods struct {
	Count    *int64 `json:"count"`
	Capacity *int64 `json:"capacity"`
	State    string `json:"state"`
}

type TopologyNode struct {
	Node             map[string]any   `json:"node"`
	Roles            []string         `json:"roles"`
	CPU              TopologyResource `json:"cpu"`
	Memory           TopologyResource `json:"memory"`
	Pods             TopologyPods     `json:"pods"`
	Hosts            []LinkedHost     `json:"hosts"`
	MetricsTimestamp *string          `json:"metrics_timestamp"`
}

type TopologyHost struct {
	LinkedHost
	NodeUIDs []string `json:"node_uids"`
	Roles    []string `json:"roles"`
	State    string   `json:"state"`
}

type NodeTopology struct {
	ClusterID    string         `json:"cluster_id"`
	Nodes        []TopologyNode `json:"nodes"`
	Hosts        []TopologyHost `json:"hosts"`
	HostsState   string         `json:"hosts_state"`
	MetricsState string         `json:"metrics_state"`
	CollectedAt  time.Time      `json:"collected_at"`
}

// NodeRoles 根据角色标签和已注册的 K3s kubelet 识别节点角色。
// K3s 的无 Agent Server 不注册 Node；调度开关、污点和 Pod 数量不改变节点角色。
func NodeRoles(node *corev1.Node) []string {
	roles := []string{}
	if node == nil {
		return roles
	}
	_, control := node.Labels["node-role.kubernetes.io/control-plane"]
	_, master := node.Labels["node-role.kubernetes.io/master"]
	_, worker := node.Labels["node-role.kubernetes.io/worker"]
	if control || master {
		roles = append(roles, "control-plane")
	}
	if worker || len(roles) == 0 || (control || master) && registeredK3sKubelet(node.Status.NodeInfo.KubeletVersion) {
		roles = append(roles, "worker")
	}
	return roles
}

func registeredK3sKubelet(value string) bool {
	if value != strings.TrimSpace(value) {
		return false
	}
	version, err := utilversion.ParseSemantic(value)
	if err != nil {
		return false
	}
	revision, ok := strings.CutPrefix(version.BuildMetadata(), "k3s")
	if !ok || revision == "" || revision[0] < '1' || revision[0] > '9' {
		return false
	}
	for _, digit := range revision {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// NodeTopology reads cluster-wide nodes and their current resources. Pod counts
// and host identities are separate permission domains and remain null when the
// current user cannot read them.
func (s *Service) NodeTopology(ctx context.Context, clusterID string, allowed map[string]bool, includeHosts bool) (*NodeTopology, error) {
	if !allowed["kubernetes.node.read"] {
		return nil, ErrResourceForbidden
	}
	ctx, cancel := s.hostValidationContext(ctx)
	defer cancel()
	ctx, query, err := s.authorizeResourceOperation(ctx, clusterID, "nodes", "", "read", false)
	if err != nil {
		return nil, err
	}
	client := query.typed
	var nodes []corev1.Node
	if s.inventoryRead(ctx) {
		def, _ := ResourceType("nodes")
		nodes, _, err = inventoryTypedList[corev1.Node](ctx, s, query, def, "", metav1.ListOptions{})
	} else {
		nodes, err = listTopologyNodes(ctx, client)
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if at, _ := InventoryReadStatus(ctx); !at.IsZero() {
		now = at
	}
	result := &NodeTopology{ClusterID: clusterID, Nodes: []TopologyNode{}, HostsState: "no_permission", MetricsState: "unavailable", CollectedAt: now}
	for i := range nodes {
		node := &nodes[i]
		copy := node.DeepCopy()
		copy.APIVersion, copy.Kind = "v1", "Node"
		copy.ManagedFields = nil
		copy.Annotations = nil
		copy.Status.NodeInfo.BootID, copy.Status.NodeInfo.MachineID, copy.Status.NodeInfo.SystemUUID = "", "", ""
		object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(copy)
		if err != nil {
			return nil, ErrTopologyIncomplete
		}
		result.Nodes = append(result.Nodes, TopologyNode{
			Node: object, Roles: NodeRoles(node),
			CPU:    TopologyResource{Capacity: topologyResourceQuantity(node.Status.Capacity, corev1.ResourceCPU), Allocatable: topologyResourceQuantity(node.Status.Allocatable, corev1.ResourceCPU)},
			Memory: TopologyResource{Capacity: topologyResourceQuantity(node.Status.Capacity, corev1.ResourceMemory), Allocatable: topologyResourceQuantity(node.Status.Allocatable, corev1.ResourceMemory)},
			Pods:   TopologyPods{Capacity: topologyPodCapacity(node.Status.Allocatable), State: "no_permission"},
		})
	}
	if allowed["kubernetes.workload.read"] {
		var counts map[string]int64
		var podErr error
		switch {
		case !s.inventoryRead(ctx):
			counts, podErr = listTopologyPodCounts(ctx, client)
		case query.authorization.enforced():
			// 命名空间授权下的快照不代表节点的完整 Pod 数量。
			podErr = ErrRBACForbidden
		default:
			def, _ := ResourceType("pods")
			var pods []corev1.Pod
			pods, _, podErr = inventoryTypedList[corev1.Pod](ctx, s, query, def, "", metav1.ListOptions{})
			counts = map[string]int64{}
			for i := range pods {
				counts[pods[i].Spec.NodeName]++
			}
		}
		for i := range result.Nodes {
			result.Nodes[i].Pods.State = "unavailable"
			if errors.Is(podErr, ErrRBACForbidden) {
				result.Nodes[i].Pods.State = "no_permission"
			}
			if podErr == nil {
				count := counts[nodes[i].Name]
				result.Nodes[i].Pods.Count, result.Nodes[i].Pods.State = &count, "ok"
			}
		}
	}
	s.fillTopologyMetrics(ctx, clusterID, nodes, result)
	if includeHosts {
		s.fillTopologyHosts(ctx, clusterID, nodes, result)
		// SSH identity lookup can outlive the native node read. Do not return
		// cached host mappings after the caller's cluster access was revoked.
		if err := s.RequireClusterPermission(ctx, clusterID, "", "kubernetes.node.read"); err != nil {
			return nil, err
		}
	}
	if at, _ := InventoryReadStatus(ctx); !at.IsZero() {
		result.CollectedAt = at
	}
	return result, nil
}

func listTopologyNodes(ctx context.Context, client kubernetes.Interface) ([]corev1.Node, error) {
	nodes := []corev1.Node{}
	continuation := ""
	seen := map[string]bool{}
	for {
		page, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{Limit: 500, Continue: continuation})
		if err != nil {
			return nil, resourceError("nodes", err)
		}
		nodes = append(nodes, page.Items...)
		continuation = page.Continue
		if continuation == "" {
			break
		}
		if seen[continuation] {
			return nil, ErrTopologyIncomplete
		}
		seen[continuation] = true
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	return nodes, nil
}

func listTopologyPodCounts(ctx context.Context, client kubernetes.Interface) (map[string]int64, error) {
	counts := map[string]int64{}
	continuation := ""
	seen := map[string]bool{}
	for {
		page, err := client.CoreV1().Pods("").List(ctx, metav1.ListOptions{Limit: 500, Continue: continuation})
		if err != nil {
			return nil, err
		}
		for _, pod := range page.Items {
			if pod.Spec.NodeName != "" {
				counts[pod.Spec.NodeName]++
			}
		}
		continuation = page.Continue
		if continuation == "" {
			return counts, nil
		}
		if seen[continuation] {
			return nil, ErrTopologyIncomplete
		}
		seen[continuation] = true
	}
}

func topologyResourceQuantity(values corev1.ResourceList, key corev1.ResourceName) *float64 {
	value, found := values[key]
	if !found {
		return nil
	}
	amount := value.AsApproximateFloat64()
	if amount < 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return nil
	}
	return &amount
}

func topologyPodCapacity(values corev1.ResourceList) *int64 {
	quantity, ok := values[corev1.ResourcePods]
	if !ok {
		return nil
	}
	capacity, exact := quantity.AsInt64()
	if !exact || capacity < 0 {
		return nil
	}
	return &capacity
}

func (s *Service) fillTopologyMetrics(ctx context.Context, clusterID string, nodes []corev1.Node, result *NodeTopology) {
	if len(nodes) == 0 {
		result.MetricsState = "ok"
		return
	}
	metrics, err := s.topologyMetrics(ctx, clusterID)
	if err != nil {
		return
	}
	indexes := make(map[string]int, len(nodes))
	for i := range nodes {
		indexes[nodes[i].Name] = i
	}
	complete := make(map[string]bool, len(nodes))
	now := time.Now().UTC()
	for _, item := range metrics.Items {
		index, exists := indexes[item.GetName()]
		if !exists {
			continue
		}
		if uid := item.GetUID(); uid != "" && uid != nodes[index].UID {
			continue
		}
		text, _, _ := unstructured.NestedString(item.Object, "timestamp")
		at, err := time.Parse(time.RFC3339Nano, text)
		if err != nil || now.Sub(at) > 2*time.Minute || at.Sub(now) > time.Minute || at.Before(nodes[index].CreationTimestamp.Time) {
			continue
		}
		values, _, _ := unstructured.NestedMap(item.Object, "usage")
		if !validUsage(values) {
			continue
		}
		cpu, memory := quantity(values["cpu"]), quantity(values["memory"])
		result.Nodes[index].CPU.Used, result.Nodes[index].Memory.Used = &cpu, &memory
		stamp := at.UTC().Format(time.RFC3339Nano)
		result.Nodes[index].MetricsTimestamp = &stamp
		complete[item.GetName()] = true
	}
	result.MetricsState = "partial"
	if len(complete) == len(nodes) {
		result.MetricsState = "ok"
	}
}

func (s *Service) topologyMetrics(ctx context.Context, clusterID string) (*unstructured.UnstructuredList, error) {
	if s.inventoryRead(ctx) {
		query, err := s.clusterQueries(ctx, clusterID)
		if err != nil {
			return nil, err
		}
		return s.inventoryMetrics(ctx, query, "nodes", "")
	}
	config, err := s.RESTConfig(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	for _, version := range []string{"v1", "v1beta1"} {
		result := &unstructured.UnstructuredList{}
		continuation := ""
		seen := map[string]bool{}
		for {
			var page *unstructured.UnstructuredList
			page, err = client.Resource(schema.GroupVersionResource{Group: "metrics.k8s.io", Version: version, Resource: "nodes"}).List(ctx, metav1.ListOptions{Limit: 500, Continue: continuation})
			if err != nil {
				break
			}
			result.Items = append(result.Items, page.Items...)
			continuation = page.GetContinue()
			if continuation == "" {
				return result, nil
			}
			if seen[continuation] {
				return nil, ErrTopologyIncomplete
			}
			seen[continuation] = true
		}
		if !apierrors.IsNotFound(err) {
			return nil, err
		}
	}
	return nil, err
}

func (s *Service) fillTopologyHosts(ctx context.Context, clusterID string, nodes []corev1.Node, result *NodeTopology) {
	result.HostsState = "unavailable"
	ids, err := clusterLinkedHostIDs(s.db.WithContext(ctx), clusterID)
	if err != nil {
		return
	}
	var hosts []model.Host
	if len(ids) > 0 {
		if err := s.db.WithContext(ctx).Where("uuid IN ?", ids).Order("name ASC").Order("uuid ASC").Find(&hosts).Error; err != nil {
			return
		}
	}
	result.Hosts, result.HostsState = []TopologyHost{}, "ok"
	for i := range result.Nodes {
		result.Nodes[i].Hosts = []LinkedHost{}
	}
	type identityResult struct {
		value hostidentity.Identity
		err   error
	}
	identities := make([]identityResult, len(hosts))
	workers := make(chan struct{}, 4)
	var wait sync.WaitGroup
	for i := range hosts {
		if !hosts[i].IsActive || hosts[i].IsBuiltin || hosts[i].Mode != model.HostModeSSH {
			identities[i].err = hostidentity.ErrUnavailable
			continue
		}
		if s.inventoryRead(ctx) {
			identities[i].value, identities[i].err = s.topologyHosts.peek(hosts[i])
			continue
		}
		select {
		case workers <- struct{}{}:
		case <-ctx.Done():
			identities[i].err = ctx.Err()
			continue
		}
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			defer func() { <-workers }()
			if s.topologyHosts == nil {
				identities[index].value, identities[index].err = s.readHostIdentity(ctx, hosts[index])
			} else {
				identities[index].value, identities[index].err = s.topologyHosts.read(ctx, hosts[index], s.readHostIdentity)
			}
		}(i)
	}
	wait.Wait()
	for i, host := range hosts {
		item := TopologyHost{LinkedHost: LinkedHost{ID: host.ID, Name: host.Name, Address: host.Address, IsActive: host.IsActive}, NodeUIDs: []string{}, Roles: []string{}, State: "unmatched"}
		if identities[i].err != nil {
			item.State, result.HostsState = "unavailable", "partial"
		} else {
			for index := range nodes {
				if !nodeMatchesHost(topologyNodeIdentity(&nodes[index]), identities[i].value) {
					continue
				}
				item.State = "matched"
				item.NodeUIDs = append(item.NodeUIDs, string(nodes[index].UID))
				item.Roles = append(item.Roles, result.Nodes[index].Roles...)
				result.Nodes[index].Hosts = append(result.Nodes[index].Hosts, item.LinkedHost)
			}
			if item.State == "unmatched" {
				result.HostsState = "partial"
			}
		}
		sort.Strings(item.Roles)
		item.Roles = compactTopologyRoles(item.Roles)
		result.Hosts = append(result.Hosts, item)
	}
}

func topologyNodeIdentity(node *corev1.Node) nodeIdentity {
	result := nodeIdentity{machineID: normalizedIdentityID(node.Status.NodeInfo.MachineID), systemUUID: normalizedIdentityID(node.Status.NodeInfo.SystemUUID), bootID: normalizedIdentityID(node.Status.NodeInfo.BootID)}
	for _, address := range node.Status.Addresses {
		if address.Type == corev1.NodeInternalIP || address.Type == corev1.NodeExternalIP {
			if ip, ok := identityIP(address.Address); ok {
				result.addresses = append(result.addresses, ip)
			}
		}
	}
	return result
}

func compactTopologyRoles(roles []string) []string {
	result := roles[:0]
	for _, role := range roles {
		if len(result) == 0 || result[len(result)-1] != role {
			result = append(result, role)
		}
	}
	return result
}

type topologyIdentityCacheEntry struct {
	digest   [32]byte
	identity hostidentity.Identity
	err      error
	expires  time.Time
	missed   bool
}

type topologyHostIdentityCache struct {
	mu      sync.Mutex
	entries map[string]topologyIdentityCacheEntry
}

func newTopologyHostIdentityCache() *topologyHostIdentityCache {
	return &topologyHostIdentityCache{entries: map[string]topologyIdentityCacheEntry{}}
}

type topologyHostTarget struct {
	model.Host
	ClusterID string
}

func (s *Service) RunTopologyHostSync(ctx context.Context) error {
	return cache.RunSnapshotWorkers(ctx, 10*time.Second, "kubernetes_topology_host_sync", 4, s.scanTopologyHosts, s.syncTopologyHost)
}

func (s *Service) scanTopologyHosts(ctx context.Context, yield func(string, topologyHostTarget) bool) error {
	var hosts []topologyHostTarget
	return s.db.WithContext(ctx).Model(&topologyHostTarget{}).Select("hosts.*, hc.runtime_id AS cluster_id").
		Joins("JOIN host_capabilities AS hc ON hc.host_id = hosts.uuid AND hc.kind = ? AND hc.runtime_id <> ''", model.HostCapabilityKubernetes).
		Where("hosts.is_active = ? AND hosts.is_builtin = ? AND hosts.mode = ?", true, false, model.HostModeSSH).
		FindInBatches(&hosts, 100, func(_ *gorm.DB, _ int) error {
			for _, host := range hosts {
				if !yield(host.ID, host) {
					return ctx.Err()
				}
			}
			return nil
		}).Error
}

func (s *Service) syncTopologyHost(ctx context.Context, target topologyHostTarget) {
	request, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, changed, err := s.topologyHosts.refresh(request, target.Host, s.readHostIdentity)
	if err != nil && ctx.Err() == nil {
		slog.WarnContext(request, "后台同步集群主机身份失败", "operation", "kubernetes_topology_host_sync", "host_id", target.ID, "err", err)
	}
	if changed && ctx.Err() == nil {
		s.notifyTopology(ctx, target.ClusterID, database.DepartmentScope{})
	}
}

func topologyHostDigest(host model.Host) [32]byte {
	return sha256.Sum256([]byte(strings.Join([]string{host.ID, host.Address, strconv.Itoa(host.SSHPort), host.SSHUsername, string(host.SSHAuthType), host.SSHCredentialCiphertext, host.SSHHostKeyFingerprint, host.ProjectID, host.DepartmentID, host.UpdatedAt.UTC().Format(time.RFC3339Nano)}, "\x00")))
}

func (cache *topologyHostIdentityCache) peek(host model.Host) (hostidentity.Identity, error) {
	digest := topologyHostDigest(host)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, found := cache.entries[host.ID]
	if !found || entry.digest != digest || time.Now().After(entry.expires) {
		// 有读者在身份过期与下一次采集之间读到不可用，回填后需要再通知一次。
		if found && !entry.missed {
			entry.missed = true
			cache.entries[host.ID] = entry
		}
		return hostidentity.Identity{}, hostidentity.ErrUnavailable
	}
	return entry.identity, entry.err
}

func (cache *topologyHostIdentityCache) read(ctx context.Context, host model.Host, reader hostIdentityReader) (hostidentity.Identity, error) {
	identity, _, err := cache.refresh(ctx, host, reader)
	return identity, err
}

func (cache *topologyHostIdentityCache) refresh(ctx context.Context, host model.Host, reader hostIdentityReader) (hostidentity.Identity, bool, error) {
	if err := ctx.Err(); err != nil {
		return hostidentity.Identity{}, false, err
	}
	digest := topologyHostDigest(host)
	now := time.Now()
	cache.mu.Lock()
	entry, found := cache.entries[host.ID]
	if found && entry.digest == digest && now.Before(entry.expires) {
		cache.mu.Unlock()
		return entry.identity, false, entry.err
	}
	cache.mu.Unlock()
	identity, err := reader(ctx, host)
	if ctx.Err() != nil {
		return hostidentity.Identity{}, false, ctx.Err()
	}
	ttl := 30 * time.Second
	if err != nil {
		ttl = 5 * time.Second
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, found = cache.entries[host.ID]
	if !found && len(cache.entries) >= 512 {
		for id, value := range cache.entries {
			if !now.Before(value.expires) {
				delete(cache.entries, id)
			}
		}
		if len(cache.entries) >= 512 {
			for id := range cache.entries {
				delete(cache.entries, id)
				break
			}
		}
	}
	cache.entries[host.ID] = topologyIdentityCacheEntry{digest: digest, identity: identity, err: err, expires: time.Now().Add(ttl)}
	// SSH 探测已规范化标识并对 IP 排序去重。续期本身不改变徽章。
	before, after := found && entry.err == nil, err == nil
	changed := before != after || after && (entry.missed || entry.identity.MachineID != identity.MachineID ||
		entry.identity.SystemUUID != identity.SystemUUID || entry.identity.BootID != identity.BootID ||
		!slices.Equal(entry.identity.Addresses, identity.Addresses))
	return identity, changed, err
}
