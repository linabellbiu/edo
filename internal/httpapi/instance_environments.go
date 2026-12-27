package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"edo/internal/model"
)

func (h pipelineHandler) instanceEnvironments(c *gin.Context) {
	settings, err := h.service.InstanceEnvironments(pipelineRequestContext(c), c.Param("id"))
	if err != nil {
		h.writeError(c, "instance_environments_list", err)
		return
	}
	c.JSON(http.StatusOK, settings)
}

func (h pipelineHandler) updateInstanceEnvironments(c *gin.Context) {
	var request struct {
		Revision     *uint64                     `json:"revision" binding:"required"`
		Environments []model.InstanceEnvironment `json:"environments" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.WarnContext(c.Request.Context(), "实例环境请求无效", "operation", "instance_environments_bind", "application_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_instance_environments", "请检查实例环境配置和版本")
		return
	}
	settings, err := h.service.UpdateInstanceEnvironments(pipelineRequestContext(c), c.Param("id"), model.InstanceEnvironmentSettings{
		Revision: *request.Revision, Environments: request.Environments,
	})
	if err != nil {
		h.writeError(c, "instance_environments_update", err)
		return
	}
	setAuditResourceID(c, c.Param("id"))
	setAuditMetadata(c, map[string]any{"revision": settings.Revision, "environment_count": len(settings.Environments)})
	c.JSON(http.StatusOK, settings)
}
