package httpapi

import (
	"context"
	"errors"
	"net/http"

	"edo/internal/infrastructure"
	"edo/internal/kube"
	"github.com/gin-gonic/gin"
)

func registerProgressiveDelivery(group *gin.RouterGroup, deps Dependencies, h clusterHandler) {
	for _, item := range []struct{ resource, permission string }{
		{"helmreleases", "kubernetes.helm"},
		{"rollouts", "kubernetes.rollout"},
	} {
		path := "/deployments/clusters/:id/" + item.resource
		read := requirePermission(deps.Access, deps.Logger, item.permission+".read")
		update := requirePermission(deps.Access, deps.Logger, item.permission+".update")
		watch := kubernetesResourceStream(deps)
		watch.deliveryPermission = item.permission + ".read"
		watch.deliveryScope = func(ctx context.Context, cluster, namespace string, change bool) error {
			return h.kube.AuthorizeDeliveryWatch(ctx, cluster, item.resource, namespace, change)
		}
		group.GET(path+"/watch", read, watch.stream)
		group.GET(path, read, func(c *gin.Context) {
			list, err := h.kube.ListProgressiveDelivery(kubernetesReadContext(c), c.Param("id"), item.resource, c.Query("namespace"), c.Query("continue"))
			if err != nil {
				h.progressiveDeliveryError(c, item.resource, err)
				return
			}
			c.Header("Cache-Control", "no-store")
			writeKubernetesInventoryHeaders(c)
			c.JSON(http.StatusOK, list)
		})
		handle := func(preview bool) gin.HandlerFunc {
			return func(c *gin.Context) {
				cluster, namespace, name := c.Param("id"), c.Query("namespace"), c.Param("name")
				setAuditResourceID(c, cluster+"/"+item.resource+"/"+namespace+"/"+name)
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
				var change kube.DeliveryChange
				if err := c.ShouldBindJSON(&change); err != nil {
					h.logger.WarnContext(c.Request.Context(), "发布资源变更请求无效", "operation", "progressive_delivery_bind", "cluster_id", cluster, "resource", item.resource, "err", err)
					writeError(c, http.StatusBadRequest, "invalid_delivery_change", kube.ErrInvalidResource.Error())
					return
				}
				authorize := requestAuthorization(deps, c, item.permission+".update")
				change.Reauthorize = func(ctx context.Context) error {
					if err := authorize(ctx); err != nil {
						return err
					}
					actor, ok := currentUser(c)
					if !ok {
						return errRequestAuthorizationDenied
					}
					readable, err := requestPermission(c, deps.Access, actor, item.permission+".read")
					if err != nil {
						return err
					}
					if !readable {
						return errRequestAuthorizationDenied
					}
					return nil
				}
				out, err := h.kube.ChangeProgressiveDelivery(c.Request.Context(), cluster, item.resource, namespace, name, change, preview)
				if err != nil {
					h.progressiveDeliveryError(c, item.resource, err)
					return
				}
				c.Header("Cache-Control", "no-store")
				c.JSON(http.StatusOK, gin.H{"item": out, "preview": preview})
			}
		}
		group.POST(path+"/:name/preview", auditAction(deps.Audits, deps.Logger, item.permission+".preview", "kubernetes_resource"), read, update, handle(true))
		group.PATCH(path+"/:name", auditAction(deps.Audits, deps.Logger, item.permission+".update", "kubernetes_resource"), read, update, handle(false))
	}
}
func (h clusterHandler) progressiveDeliveryError(c *gin.Context, resource string, err error) {
	switch {
	case errors.Is(err, kube.ErrDeliveryController):
		writeError(c, http.StatusNotFound, "delivery_controller_missing", kube.ErrDeliveryController.Error())
	case errors.Is(err, kube.ErrDeliveryState):
		writeError(c, http.StatusConflict, "delivery_state_changed", kube.ErrDeliveryState.Error())
	case errors.Is(err, kube.ErrDeliveryVersion):
		writeError(c, http.StatusBadRequest, "delivery_version_invalid", kube.ErrDeliveryVersion.Error())
	case errors.Is(err, errRequestAuthorizationDenied):
		writeError(c, http.StatusForbidden, "permission_denied", errRequestAuthorizationDenied.Error())
	case errors.Is(err, infrastructure.ErrDenied):
		writeError(c, http.StatusForbidden, "delivery_target_forbidden", infrastructure.ErrDenied.Error())
	default:
		h.resourceError(c, "progressive_delivery_"+resource, err)
	}
}
