package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"edo/internal/host"
	"edo/internal/kube"
	"edo/internal/model"
)

// 未指定范围才读目录。显式空范围、错误标识及过长列表都不能退化为全量读取。
func inventoryIDs(c *gin.Context, logger *slog.Logger, hosts bool) ([]string, bool) {
	raw, present := c.GetQueryArray("ids")
	if !present {
		return nil, true
	}
	if len(raw) == 1 {
		ids := strings.Split(raw[0], ",")
		unique := make([]string, 0, len(ids))
		seen := make(map[string]bool, len(ids))
		valid := len(ids) <= 500
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if _, err := uuid.Parse(id); err != nil && !(hosts && id == model.BuiltinLocalHostID) {
				valid = false
				break
			}
			if !seen[id] {
				seen[id] = true
				unique = append(unique, id)
			}
		}
		if valid {
			return unique, true
		}
	}
	logger.Warn("资源范围参数无效", "operation", "inventory_ids", "path", c.FullPath(), "request_id", requestIDFrom(c))
	writeError(c, http.StatusBadRequest, "invalid_request", "请选择有效的资源后重试")
	return nil, false
}

type infrastructureSummary struct {
	Known    int `json:"known"`
	Affected int `json:"affected"`
	Unknown  int `json:"unknown"`
}

func summarizeHosts(statuses []host.Status) (result infrastructureSummary) {
	for _, status := range statuses {
		if !status.IsActive {
			continue
		}
		var state model.HostCapabilityStatus
		for _, capability := range status.Capabilities {
			if capability.Kind == model.HostCapabilitySSH || capability.Kind == model.HostCapabilityLocalExec {
				state = capability.Status
				break
			}
		}
		switch state {
		case model.HostCapabilityReady:
			result.Known++
		case model.HostCapabilityUnreachable:
			result.Known++
			result.Affected++
		default:
			result.Unknown++
		}
	}
	return
}

func summarizeClusters(statuses []kube.ConnectionStatus, now time.Time) (result infrastructureSummary) {
	for _, status := range statuses {
		if status.Reason == "disabled" {
			continue
		}
		if status.ExpiresAt != nil && !status.ExpiresAt.After(now) {
			result.Unknown++
			continue
		}
		switch status.Status {
		case "connected":
			result.Known++
		case "restricted", "unreachable":
			result.Known++
			result.Affected++
		default:
			result.Unknown++
		}
	}
	return
}
