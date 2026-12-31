package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	hostmanager "edo/internal/host"
)

func (h hostHandler) bandwidthHosts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	hosts, err := h.service.BandwidthHosts(c.Request.Context())
	if err != nil {
		h.logger.WarnContext(c.Request.Context(), "读取带宽管理目录失败", "operation", "host_bandwidth_list", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusServiceUnavailable, "host_bandwidth_failed", hostmanager.ErrBandwidthUnavailable.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"hosts": hosts})
}

func (h hostHandler) bandwidth(c *gin.Context) {
	ctx, id := c.Request.Context(), c.Param("id")
	var snapshot *hostmanager.BandwidthView
	var err error
	c.Header("Cache-Control", "no-store")
	if c.Request.Method == http.MethodPut {
		actor, ok := currentUser(c)
		if !ok || actor == nil {
			h.logger.WarnContext(ctx, "带宽管理操作者不存在", "operation", "host_bandwidth_actor", "request_id", requestIDFrom(c))
			writeError(c, http.StatusUnauthorized, "unauthorized", "请重新登录")
			return
		}
		// 只允许显式启停，不把缺失或被截断的开关解释成停用。
		var req struct {
			hostmanager.BandwidthInput
			Enabled *bool `json:"enabled"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
		if bindErr := c.ShouldBindJSON(&req); bindErr != nil || req.Enabled == nil {
			h.logger.WarnContext(ctx, "带宽管理请求格式错误", "operation", "host_bandwidth_bind", "host_id", id, "request_id", requestIDFrom(c), "err", bindErr)
			writeError(c, http.StatusBadRequest, "invalid_host_bandwidth", hostmanager.ErrBandwidthInput.Error())
			return
		}
		req.BandwidthInput.Enabled = *req.Enabled
		snapshot, err = h.service.SaveBandwidth(ctx, actor.ID, id, req.BandwidthInput)
	} else {
		snapshot, err = h.service.Bandwidth(ctx, id)
	}
	if err != nil {
		h.logger.WarnContext(ctx, "处理带宽管理请求失败", "operation", "host_bandwidth", "host_id", id, "request_id", requestIDFrom(c), "err", err)
		status, code := http.StatusConflict, "host_bandwidth_failed"
		switch {
		case errors.Is(err, hostmanager.ErrBandwidthVersion):
			code = "host_bandwidth_version"
		case errors.Is(err, hostmanager.ErrBandwidthInput):
			status = http.StatusBadRequest
		case errors.Is(err, hostmanager.ErrBandwidthTarget):
			status = http.StatusNotFound
		case errors.Is(err, hostmanager.ErrBandwidthPermission):
			status = http.StatusForbidden
		case errors.Is(err, hostmanager.ErrBandwidthUnavailable):
			status = http.StatusServiceUnavailable
		}
		writeError(c, status, code, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"bandwidth": snapshot})
}
