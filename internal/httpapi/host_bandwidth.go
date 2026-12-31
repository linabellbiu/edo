package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	hostmanager "edo/internal/host"
)

func (h hostHandler) bandwidthHosts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	hosts, err := h.service.BandwidthHosts(c.Request.Context())
	if err != nil {
		h.logger.WarnContext(c.Request.Context(), "读取带宽管理目录失败", "operation", "host_bandwidth_list", "request_id", requestIDFrom(c), "err", err)
		if errors.Is(err, hostmanager.ErrBandwidthPermission) {
			writeError(c, http.StatusForbidden, "host_bandwidth_failed", hostmanager.ErrBandwidthPermission.Error())
			return
		}
		writeError(c, http.StatusServiceUnavailable, "host_bandwidth_failed", hostmanager.ErrBandwidthUnavailable.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"hosts": hosts})
}

func (h hostHandler) bandwidthNetwork(c *gin.Context) {
	ctx, id := c.Request.Context(), c.Param("id")
	c.Header("Cache-Control", "no-store")
	actor, ok := currentUser(c)
	if !ok || actor == nil {
		h.logger.WarnContext(ctx, "读取出口网卡缺少操作者", "operation", "host_bandwidth_network_actor", "host_id", id, "request_id", requestIDFrom(c))
		writeError(c, http.StatusUnauthorized, "unauthorized", "请重新登录")
		return
	}
	network, err := h.service.BandwidthNetwork(ctx, actor.ID, id, c.Query("interface"))
	if err != nil {
		h.logger.WarnContext(ctx, "读取主机出口网卡失败", "operation", "host_bandwidth_network", "host_id", id, "request_id", requestIDFrom(c), "err", err)
		status := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, hostmanager.ErrBandwidthInput):
			status = http.StatusBadRequest
		case errors.Is(err, hostmanager.ErrBandwidthTarget):
			status = http.StatusNotFound
		case errors.Is(err, hostmanager.ErrBandwidthPermission):
			status = http.StatusForbidden
		}
		writeError(c, status, "host_bandwidth_network_failed", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"network": network})
}

// 带宽池使用独立的 ID，主机关联与带宽配置分别提交，避免遗漏字段导致误解绑或误停用。
func (h hostHandler) bandwidthPool(c *gin.Context) {
	ctx, id := c.Request.Context(), c.Param("id")
	c.Header("Cache-Control", "no-store")
	actor, ok := currentUser(c)
	if !ok || actor == nil {
		h.logger.WarnContext(ctx, "管理带宽缺少操作者", "operation", "host_bandwidth_pool_actor", "request_id", requestIDFrom(c))
		writeError(c, http.StatusUnauthorized, "unauthorized", "请重新登录")
		return
	}
	var pool *hostmanager.BandwidthPool
	var err error
	status := http.StatusOK
	switch c.Request.Method {
	case http.MethodGet:
		pools, err := h.service.BandwidthPools(ctx, actor.ID)
		if err != nil {
			h.bandwidthPoolError(c, err)
			return
		}
		c.JSON(status, gin.H{"pools": pools})
		return
	case http.MethodPost:
		if id == "" {
			var req struct {
				Name      string `json:"name"`
				TotalMbps int    `json:"total_mbps"`
			}
			if err = bindBandwidthPool(c, &req); err == nil {
				pool, err = h.service.CreateBandwidthPool(ctx, actor.ID, req.Name, req.TotalMbps)
			}
			status = http.StatusCreated
		} else {
			var req hostmanager.BandwidthMembership
			if err = bindBandwidthPool(c, &req); err == nil {
				// 批量调整最多耗时 40 秒，失败时还需预留 15 秒恢复已撤销的限速。
				controller := http.NewResponseController(c.Writer)
				if deadlineErr := controller.SetWriteDeadline(time.Now().Add(time.Minute)); deadlineErr != nil && !errors.Is(deadlineErr, http.ErrNotSupported) {
					h.logger.WarnContext(ctx, "设置带宽主机变更响应期限失败", "operation", "host_bandwidth_members_deadline", "pool_id", id, "request_id", requestIDFrom(c), "err", deadlineErr)
					writeError(c, http.StatusServiceUnavailable, "host_bandwidth_failed", hostmanager.ErrBandwidthUnavailable.Error())
					return
				}
				pool, err = h.service.ChangeBandwidthMembers(ctx, actor.ID, id, req)
				if err == nil {
					setAuditMetadata(c, map[string]any{"action": req.Action, "host_count": len(req.HostIDs)})
				}
			}
		}
	case http.MethodPut:
		var req hostmanager.BandwidthPool
		if err = bindBandwidthPool(c, &req); err == nil {
			if req.Mode == "" || req.ID != "" && req.ID != id {
				err = hostmanager.ErrBandwidthInput
			} else {
				pool, err = h.service.SaveBandwidthPool(ctx, actor.ID, id, req)
			}
		}
	case http.MethodDelete:
		err = h.service.DeleteBandwidthPool(ctx, actor.ID, id, c.Query("version"))
		if err == nil {
			c.Status(http.StatusNoContent)
			return
		}
	}
	if err != nil {
		h.bandwidthPoolError(c, err)
		return
	}
	setAuditResourceID(c, pool.ID)
	c.JSON(status, gin.H{"pool": pool})
}

// 500 台主机的完整配置可超过旧策略的 16 KiB 限制，仍只接受一个完整的 JSON 对象。
func bindBandwidthPool(c *gin.Context, req any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(req); err != nil {
		return errors.Join(hostmanager.ErrBandwidthInput, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.Join(hostmanager.ErrBandwidthInput, err)
	}
	return nil
}

func (h hostHandler) bandwidthPoolError(c *gin.Context, err error) {
	h.logger.WarnContext(c.Request.Context(), "管理带宽池失败", "operation", "host_bandwidth_pool", "method", c.Request.Method, "path", c.FullPath(), "pool_id", c.Param("id"), "request_id", requestIDFrom(c), "err", err)
	status, code := http.StatusConflict, "host_bandwidth_failed"
	message := err.Error()
	switch {
	case errors.Is(err, hostmanager.ErrBandwidthInput):
		status, message = http.StatusBadRequest, hostmanager.ErrBandwidthInput.Error()
	case errors.Is(err, hostmanager.ErrBandwidthName), errors.Is(err, hostmanager.ErrBandwidthQuota), errors.Is(err, hostmanager.ErrBandwidthPriority),
		errors.Is(err, hostmanager.ErrBandwidthMinimum), errors.Is(err, hostmanager.ErrBandwidthMinimumTotal):
		status = http.StatusBadRequest
	case errors.Is(err, hostmanager.ErrBandwidthPoolMissing), errors.Is(err, hostmanager.ErrBandwidthTarget):
		status = http.StatusNotFound
	case errors.Is(err, hostmanager.ErrBandwidthPermission):
		status = http.StatusForbidden
	case errors.Is(err, hostmanager.ErrBandwidthVersion):
		code = "host_bandwidth_version"
	case errors.Is(err, hostmanager.ErrBandwidthUnavailable):
		status = http.StatusServiceUnavailable
	}
	writeError(c, status, code, message)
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
