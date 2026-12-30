package kube

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"edo/internal/database"
	"edo/internal/logredact"
)

// 只保存徽章依赖的节点摘要。基础凭据被拒绝后的成员快照沿用该成员的通知范围。
type topologySnapshot struct {
	clusterID string
	scope     database.DepartmentScope
	digest    [32]byte
}

func nodeTopologySnapshot(ctx context.Context, target inventoryTarget, items []unstructured.Unstructured) *topologySnapshot {
	snapshot := &topologySnapshot{clusterID: target.key.cluster}
	if target.subject != nil {
		if target.subject.UserID == "" {
			return nil
		}
		snapshot.scope = database.DepartmentScope{
			ProjectID: target.subject.ProjectID, DepartmentID: target.subject.DepartmentID, UserID: target.subject.UserID,
		}
	}
	// collectInventory 已按节点名称排序。IP 列表的顺序和重复项不影响主机匹配。
	hash := sha256.New()
	for i := range items {
		var node corev1.Node
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(items[i].Object, &node); err != nil {
			slog.WarnContext(ctx, "读取节点角色快照失败", "operation", "kubernetes_topology_snapshot", "cluster_id", target.key.cluster, "err", logredact.Text(err.Error()))
			return nil
		}
		identity := topologyNodeIdentity(&node)
		addresses := make([]string, 0, len(identity.addresses))
		for _, address := range identity.addresses {
			addresses = append(addresses, address.String())
		}
		slices.Sort(addresses)
		_, _ = hash.Write([]byte(strings.Join([]string{
			node.Name, string(node.UID), strings.Join(NodeRoles(&node), ","),
			identity.machineID, identity.systemUUID, identity.bootID,
			strings.Join(slices.Compact(addresses), ","), "",
		}, "\x00")))
	}
	snapshot.digest = [32]byte(hash.Sum(nil))
	return snapshot
}

// 基础凭据恢复后的在途成员采集仍可结束，但读取已不再使用它的结果。
func (cache *resourceInventory) topologyVisibleLocked(key inventoryCollectionKey) bool {
	if key.principal == "" {
		return true
	}
	key.principal = ""
	base := cache.entries[key]
	return base.last == nil && errors.Is(base.err, ErrResourceForbidden)
}

func changedTopology(before, after *inventoryCollection) *topologySnapshot {
	if before == after {
		return nil
	}
	if before == nil {
		return after.topology
	}
	if after == nil || after.topology == nil {
		return before.topology
	}
	if before.topology == nil || before.topology.digest != after.topology.digest || time.Since(before.at) > inventoryMaxAge {
		return after.topology
	}
	return nil
}

func (s *Service) notifyTopology(ctx context.Context, clusterID string, scope database.DepartmentScope) {
	if s.realtime != nil && clusterID != "" {
		s.realtime.Changed(database.WithDepartmentScope(ctx, scope), "cluster_topology", clusterID)
	}
}
