package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"edo/internal/kube"
)

func (h clusterHandler) kubernetesConnectionStatuses(c *gin.Context) {
	ids, ok := inventoryIDs(c, h.logger, false)
	if !ok {
		return
	}
	statuses, err := h.kube.ConnectionStatuses(c.Request.Context(), ids, c.Query("refresh") == "true")
	if err != nil {
		h.logger.Error("查询 Kubernetes 集群连接状态失败", "operation", "kubernetes_connection_status", "request_id", requestIDFrom(c), "err", err)
		if errors.Is(err, kube.ErrRBACForbidden) {
			writeError(c, http.StatusForbidden, "kubernetes_forbidden", "无权查看集群连接状态")
		} else if errors.Is(err, kube.ErrConnectionStatusLimit) {
			writeError(c, http.StatusBadRequest, "invalid_request", kube.ErrConnectionStatusLimit.Error())
		} else {
			writeInternalError(c)
		}
		return
	}
	if c.Query("summary") == "true" {
		c.JSON(http.StatusOK, summarizeClusters(statuses, time.Now()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"statuses": statuses})
}
