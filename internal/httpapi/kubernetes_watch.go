package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"time"

	"edo/internal/access"
	"edo/internal/kube"
	"edo/internal/model"
	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/util/validation"
)

type kubernetesWatchService interface {
	SubscribeResourceChanges(context.Context, string, []string, map[string]bool) (<-chan kube.ResourceChange, error)
	Find(context.Context, string) (*model.KubernetesCluster, error)
}

type kubernetesWatchHandler struct {
	service            kubernetesWatchService
	access             *access.Service
	logger             *slog.Logger
	authorization      func(*gin.Context, ...string) func() bool
	deliveryPermission string
	deliveryScope      func(context.Context, string, string, bool) error
	heartbeat          time.Duration
}

func streamKubernetesResources(deps Dependencies) gin.HandlerFunc {
	return kubernetesResourceStream(deps).stream
}

func kubernetesResourceStream(deps Dependencies) kubernetesWatchHandler {
	return kubernetesWatchHandler{
		service: deps.Kubernetes, access: deps.Access, logger: deps.Logger,
		authorization: func(c *gin.Context, permissions ...string) func() bool {
			return streamAuthorization(deps, c, permissions...)
		},
	}
}

func kubernetesReadContext(c *gin.Context) context.Context {
	ctx := kube.WithInventoryRead(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	return ctx
}

func writeKubernetesInventoryHeaders(c *gin.Context) {
	at, stale := kube.InventoryReadStatus(c.Request.Context())
	if at.IsZero() {
		return
	}
	c.Header("X-EDO-Snapshot-Collected-At", at.Format(time.RFC3339Nano))
	state := "ok"
	if stale {
		state = "stale"
	}
	c.Header("X-EDO-Snapshot-State", state)
}

// Read permissions are derived from the same resource registry as the proxy.
// Keeping the permission map per request also prevents a privileged subscriber's
// notifications from leaking through a shared informer to another subscriber.
func kubernetesReadAccess(ctx context.Context, service *access.Service, user *model.User) (map[string]bool, error) {
	allowed := map[string]bool{}
	for _, permission := range kube.ResourceReadPermissions() {
		value, err := service.HasPermission(ctx, user, permission)
		if err != nil {
			return nil, err
		}
		allowed[permission] = value
	}
	return allowed, nil
}

func (h kubernetesWatchHandler) stream(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "unauthorized", "请先登录")
		return
	}
	namespaces := c.QueryArray("namespace")
	if len(namespaces) > 32 || (h.deliveryScope != nil && (len(namespaces) != 1 || namespaces[0] == "*")) {
		clusterHandler{logger: h.logger}.resourceError(c, "kubernetes_watch_namespace", kube.ErrInvalidResource)
		return
	}
	for _, namespace := range namespaces {
		if namespace != "*" && len(validation.IsDNS1123Label(namespace)) != 0 {
			clusterHandler{logger: h.logger}.resourceError(c, "kubernetes_watch_namespace", kube.ErrInvalidResource)
			return
		}
	}
	var allowed map[string]bool
	if h.deliveryScope != nil {
		allowed = map[string]bool{h.deliveryPermission: true}
	} else {
		var err error
		allowed, err = kubernetesReadAccess(c.Request.Context(), h.access, user)
		if err != nil {
			clusterHandler{logger: h.logger}.resourceError(c, "kubernetes_watch_permissions", err)
			return
		}
	}
	permissions := []string{}
	for permission, value := range allowed {
		if value {
			permissions = append(permissions, permission)
		}
	}
	if len(permissions) == 0 {
		writeError(c, http.StatusForbidden, "forbidden", "没有查看集群资源的权限")
		return
	}
	sort.Strings(permissions)
	// The shared long-lived-session guard validates login, current identity and
	// project membership. Check every original read permission as well: losing
	// only one category must not leave the original subscription authorized.
	sessionAuthorized := h.authorization(c, permissions...)
	ctx, cancel := context.WithCancel(kube.WithInventoryRead(c.Request.Context()))
	defer cancel()
	authorized := func(change bool) bool {
		if !sessionAuthorized() {
			return false
		}
		if h.deliveryScope != nil {
			return h.deliveryScope(ctx, c.Param("id"), namespaces[0], change) == nil
		}
		for _, permission := range permissions {
			value, err := h.access.HasPermission(c.Request.Context(), user, permission)
			if err != nil || !value {
				return false
			}
		}
		return true
	}
	if !authorized(false) {
		writeError(c, http.StatusForbidden, "forbidden", "集群资源查看授权已失效")
		return
	}
	changes, err := h.service.SubscribeResourceChanges(ctx, c.Param("id"), namespaces, allowed)
	if err != nil {
		clusterHandler{logger: h.logger}.resourceError(c, "kubernetes_watch_subscribe", err)
		return
	}
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	writer := http.ResponseWriter(c.Writer)
	// Gin 的 Flush 不返回底层错误；正文仍由 Gin 写入以保留状态与字节统计。
	if unwrapper, ok := c.Writer.(interface{ Unwrap() http.ResponseWriter }); ok {
		writer = unwrapper.Unwrap()
	}
	controller := http.NewResponseController(writer)
	logWriteError := func(operation string, err error) {
		h.logger.WarnContext(ctx, "推送集群资源变更失败", "operation", operation, "request_id", requestIDFrom(c), "cluster_id", c.Param("id"), "err", err)
	}
	clearWriteDeadline := func() bool {
		if err := controller.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
			logWriteError("kubernetes_watch_clear_write_deadline", err)
			return false
		}
		return true
	}
	defer clearWriteDeadline()
	write := func(event string, payload any) bool {
		if !authorized(event == "change") {
			return false
		}
		data, err := json.Marshal(payload)
		if err != nil {
			logWriteError("kubernetes_watch_encode", err)
			return false
		}
		if err := controller.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			logWriteError("kubernetes_watch_set_write_deadline", err)
			return false
		}
		if _, err := c.Writer.Write([]byte("event: " + event + "\ndata: " + string(data) + "\n\n")); err != nil {
			logWriteError("kubernetes_watch_write", err)
			return false
		}
		if err := controller.Flush(); err != nil {
			logWriteError("kubernetes_watch_flush", err)
			return false
		}
		// 空闲阶段不能保留写入期限，否则会截断退出响应或重置 HTTP/2 流。
		return clearWriteDeadline()
	}
	// "ready" only acknowledges the SSE transport. A reset/change from the
	// subscriber asks the browser to read again after informer synchronization.
	if !write("ready", struct{}{}) {
		return
	}
	interval := h.heartbeat
	if interval <= 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case change, open := <-changes:
			if !open {
				return
			}
			if slices.Contains([]string{"reset", "degraded", "synced"}, change.Type) {
				resource, known := kube.ResourceType(change.Resource)
				if h.deliveryScope == nil && change.Type == "reset" && known && (resource.Resource == "namespaces" || allowed[resource.Permission+".read"]) {
					change = kube.ResourceChange{Type: change.Type, Resource: resource.Resource}
				} else {
					change = kube.ResourceChange{Type: change.Type}
				}
			} else {
				if !slices.Contains([]string{"ADDED", "MODIFIED", "DELETED"}, change.Type) {
					continue
				}
				resource, known := kube.ResourceType(change.Resource)
				if !known || !allowed[resource.Permission+".read"] ||
					(resource.Namespaced && len(namespaces) > 0 && !slices.Contains(namespaces, "*") && !slices.Contains(namespaces, change.Namespace)) {
					continue
				}
			}
			if !write("change", change) {
				return
			}
		case <-ticker.C:
			// Resolve scope and enabled state afresh even on an idle stream;
			// informer connection invalidation is also handled by the service.
			cluster, err := h.service.Find(ctx, c.Param("id"))
			if err != nil || !cluster.IsActive || !write("ping", struct{}{}) {
				return
			}
		}
	}
}
