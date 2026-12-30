package kube

import (
	"context"
	"log/slog"
	"slices"
	"sync"

	"edo/internal/access"
	authorizationv1 "k8s.io/api/authorization/v1"
)

// ReadableTopologyChanges 仅检查订阅与真实变更的交集，不创建监听器、同步授权或拉取节点列表。
func (s *Service) ReadableTopologyChanges(ctx context.Context, ids []string) map[string]bool {
	visible := make(map[string]bool, len(ids))
	def, _ := ResourceType("nodes")
	ctx = WithInventoryRead(ctx)
	for batch := range slices.Chunk(ids, 500) {
		clusters, grants, err := s.loadAuthorizedClusters(ctx, batch, func(fresh *access.FreshProjectAuthorization) bool {
			return fresh.Permissions["kubernetes.node.read"]
		})
		if err != nil {
			continue
		}
		var native []string
		for _, cluster := range clusters {
			grant, ok := grants[cluster.ID]
			if !ok || grant.err != nil || !grant.authorization.permitsResourceOperation(def, "", "read", false) {
				continue
			}
			if grant.authorization.enforced() {
				native = append(native, cluster.ID)
				continue
			}
			visible[cluster.ID] = true
		}
		// 启用原生 RBAC 的集群还需复核当前身份的 list 权限。限制同时在途的检查，不限制订阅总数。
		var wg sync.WaitGroup
		workers := make(chan struct{}, 4)
		var mu sync.Mutex
		for _, id := range native {
			if ctx.Err() != nil {
				break
			}
			workers <- struct{}{}
			wg.Go(func() {
				defer func() { <-workers }()
				checkCtx, q, err := s.authorizeResourceOperation(ctx, id, "nodes", "", "read", false)
				if err == nil {
					err = s.reviewCachedAuthorization(checkCtx, q, []authorizationv1.ResourceAttributes{inventoryAttributes(def, "", "", "list")})
				}
				if err != nil {
					slog.DebugContext(ctx, "跳过未通过原生授权的节点拓扑通知", "operation", "kubernetes_topology_event_access", "cluster_id", id, "err", err)
					return
				}
				mu.Lock()
				visible[id] = true
				mu.Unlock()
			})
		}
		wg.Wait()
	}
	return visible
}
