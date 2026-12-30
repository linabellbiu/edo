package kube

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"edo/internal/database"
	"edo/internal/hostidentity"
	"edo/internal/model"
)

func TestTopologyEventsOnlyForRoleAndHostMatchingChanges(t *testing.T) {
	s := &Service{}
	s.ConfigureInventoryMonitoring()
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: "unrelated"})
	def, _ := ResourceType("nodes")
	target := inventoryTarget{key: inventoryKey("cluster-a", [32]byte{1}, def, ""), def: def}
	var latest *inventoryCollection
	var count int
	s.ConfigureRealtime(rbacEvents(func(ctx context.Context, resource, id string) {
		scope, _ := database.DepartmentScopeFromContext(ctx)
		if resource != "cluster_topology" || id != target.key.cluster || scope.UserID != "" {
			t.Fatal("基础节点通知应只携带所属集群标识", resource, id, scope)
		}
		if !s.inventory.mu.TryLock() {
			t.Fatal("不能在持有库存锁时发送通知")
		}
		defer s.inventory.mu.Unlock()
		if s.inventory.entries[target.key].last != latest {
			t.Fatal("通知到达时新快照尚不可读")
		}
		count++
	}))
	store := func(reason string, changed bool, nodes ...*corev1.Node) {
		t.Helper()
		latest = &inventoryCollection{at: time.Now(), signatures: make(map[string][32]byte)}
		for _, node := range nodes {
			value, err := runtime.DefaultUnstructuredConverter.ToUnstructured(node)
			if err != nil {
				t.Fatal(err)
			}
			if err := latest.add(def, &unstructured.Unstructured{Object: value}); err != nil {
				t.Fatal(err)
			}
		}
		before := count
		s.storeInventory(ctx, target, latest, nil)
		if count-before > 1 || (count != before) != changed {
			t.Fatalf("%s，期望变更 %v，实际通知 %d 次", reason, changed, count-before)
		}
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "node-1"}}
	node.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.1"}, {Type: corev1.NodeExternalIP, Address: "192.0.2.2"}}
	store("首次就绪", true, node)
	node.ResourceVersion = "2"
	node.Labels = map[string]string{"ordinary": "annotation", "node-role.kubernetes.io/worker": ""}
	node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, LastHeartbeatTime: metav1.Now()}}
	node.Status.NodeInfo.KubeletVersion = "v1.35.1"
	slices.Reverse(node.Status.Addresses)
	node.Status.Addresses = append(node.Status.Addresses, node.Status.Addresses[0])
	store("心跳、版本、无关标签及 IP 顺序变化", false, node)
	node.Labels = map[string]string{"node-role.kubernetes.io/control-plane": ""}
	store("变更角色", true, node)
	node.Status.NodeInfo.KubeletVersion = "v1.35.1+k3s1"
	store("K3s Server 注册 Agent", true, node)
	node.Status.NodeInfo.KubeletVersion = "v1.35.2+k3s2"
	store("升级后角色未变", false, node)
	node.Status.NodeInfo.MachineID = "1234567890abcdef1234567890abcdef"
	store("机器标识变更", true, node)
	node.Status.NodeInfo.MachineID = "{12345678-90AB-CDEF-1234-567890ABCDEF}"
	store("机器标识格式等价", false, node)
	node.Status.Addresses[1].Address = "192.0.2.3"
	store("主机 IP 变更", true, node)
	node.UID = "replacement"
	store("同名节点替换", true, node)
	store("节点删除", true)
	store("空集群再次同步", false)
	before := count
	for _, other := range []ResourceDefinition{inventoryMetricDefinition("nodes"), inventoryMetricDefinition("pods")} {
		s.storeInventory(ctx, inventoryTarget{key: inventoryKey(target.key.cluster, target.key.version, other, ""), def: other}, &inventoryCollection{at: time.Now()}, nil)
	}
	if count != before {
		t.Fatal("指标采样触发了角色通知")
	}
}

func TestTopologyEventsPreserveSubjectAndCacheAvailability(t *testing.T) {
	s := &Service{}
	s.ConfigureInventoryMonitoring()
	def, _ := ResourceType("nodes")
	target := inventoryTarget{key: inventoryKey("cluster-b", [32]byte{2}, def, ""), def: def}
	base := target
	s.storeInventory(t.Context(), target, nil, ErrResourceForbidden)
	target.subject = &model.KubernetesRBACSubject{UserID: "alice", ProjectID: "project", DepartmentID: "dept"}
	target.key.principal = rbacPrincipal("project", "alice", "policy")
	var count int
	s.ConfigureRealtime(rbacEvents(func(ctx context.Context, resource, id string) {
		scope, ok := database.DepartmentScopeFromContext(ctx)
		if !ok || scope != (database.DepartmentScope{UserID: "alice", ProjectID: "project", DepartmentID: "dept"}) ||
			resource != "cluster_topology" || id != target.key.cluster {
			t.Fatal("成员专属节点通知超出授权范围", resource, id, scope)
		}
		count++
	}))
	store := func(collection *inventoryCollection, err error, want int) {
		t.Helper()
		s.storeInventory(t.Context(), target, collection, err)
		if count != want {
			t.Fatalf("缓存状态变更通知累计 %d 次，期望 %d 次", count, want)
		}
	}
	store(&inventoryCollection{at: time.Now()}, nil, 1)
	store(nil, ErrClusterUnreachable, 1)
	store(&inventoryCollection{at: time.Now()}, nil, 1)
	store(nil, ErrRBACForbidden, 2)
	store(nil, ErrRBACForbidden, 2)
	store(&inventoryCollection{at: time.Now()}, nil, 3)
	s.inventory.entries[target.key].last.at = time.Now().Add(-2 * inventoryMaxAge)
	store(&inventoryCollection{at: time.Now(), bytes: 64}, nil, 4)
	// 其他资源挤掉当前成员可读的节点时，仍按原节点的集群和成员范围通知。
	other, _ := ResourceType("pods")
	oldest := s.inventory.entries[target.key]
	oldest.attempt = time.Now().Add(-time.Minute)
	s.inventory.entries[target.key] = oldest
	otherTarget := inventoryTarget{key: inventoryKey("cluster-c", [32]byte{3}, other, ""), def: other}
	s.storeInventory(t.Context(), otherTarget, &inventoryCollection{at: time.Now(), bytes: inventoryTotalLimit}, nil)
	if count != 5 {
		t.Fatal("成员专属节点被淘汰时缺少失效通知")
	}
	s.inventory.store(base.key, base.def, &inventoryCollection{at: time.Now()}, nil)
	store(&inventoryCollection{at: time.Now()}, nil, 5)
}

func TestTopologyEventsFollowHostIdentityAndIgnoreRenewals(t *testing.T) {
	s := &Service{topologyHosts: newTopologyHostIdentityCache()}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: "unrelated"})
	host := topologyHostTarget{Host: model.Host{ID: "host", Address: "192.0.2.1"}, ClusterID: "cluster-c"}
	identity := hostidentity.Identity{Addresses: []string{"192.0.2.1"}}
	var probeErr error
	s.hostIdentityProbe = func(context.Context, model.Host) (hostidentity.Identity, error) { return identity, probeErr }
	var count int
	s.ConfigureRealtime(rbacEvents(func(ctx context.Context, resource, id string) {
		scope, _ := database.DepartmentScopeFromContext(ctx)
		if resource != "cluster_topology" || id != host.ClusterID || scope.UserID != "" {
			t.Fatal("主机身份变更通知目标错误", resource, id, scope)
		}
		value, err := s.topologyHosts.peek(host.Host)
		if !errors.Is(err, probeErr) || !slices.Equal(value.Addresses, identity.Addresses) {
			t.Fatal("通知到达时主机身份尚未更新")
		}
		count++
	}))
	refresh := func(want int) {
		t.Helper()
		s.syncTopologyHost(ctx, host)
		if count != want {
			t.Fatalf("主机身份通知累计 %d 次，期望 %d 次", count, want)
		}
		entry := s.topologyHosts.entries[host.ID]
		entry.expires = time.Now().Add(-time.Second)
		s.topologyHosts.entries[host.ID] = entry
	}
	refresh(1)
	refresh(1)
	if _, err := s.topologyHosts.peek(host.Host); !errors.Is(err, hostidentity.ErrUnavailable) {
		t.Fatal("过期身份应不可用")
	}
	refresh(2)
	identity.Addresses = []string{"192.0.2.2"}
	refresh(3)
	probeErr = hostidentity.ErrUnavailable
	refresh(4)
	refresh(4)
	probeErr = nil
	refresh(5)
}

func TestTopologyHostScanUsesLinkedCluster(t *testing.T) {
	s := newKubeTestService(t, time.Second)
	linkedHostFixture(t, s, "unlinked", "")
	// 跨过一次批量读取边界，检验翻页仍使用主机主键。
	var hosts []model.Host
	var links []model.HostCapability
	want := make(map[string]string)
	for i := range 101 {
		id := fmt.Sprintf("linked-%d", i)
		want[id] = fmt.Sprintf("cluster-%d", i%3)
		hosts = append(hosts, model.Host{ID: id, Name: id, Mode: model.HostModeSSH, Address: "192.0.2.1", IsActive: true})
		links = append(links, model.HostCapability{HostID: id, Kind: model.HostCapabilityKubernetes, RuntimeID: want[id]})
	}
	if err := s.db.Create(&hosts).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(&links).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.scanTopologyHosts(t.Context(), func(key string, target topologyHostTarget) bool {
		if key != target.ID || want[key] == "" || target.ClusterID != want[key] || target.Address != "192.0.2.1" {
			t.Fatal("主机采集任务与目标集群不匹配", key, target.ClusterID)
		}
		delete(want, key)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if len(want) != 0 {
		t.Fatal("主机采集遗漏已关联集群的主机", len(want))
	}
}
