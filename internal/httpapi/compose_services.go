package httpapi

import (
	"edo/internal/pipeline"
	"github.com/gin-gonic/gin"
	"net/http"
)

func (h pipelineHandler) composeServices(c *gin.Context) {
	var request pipeline.ComposeServicesInput
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("Compose 服务解析请求无效", "operation", "compose_services_bind", "application_id", c.Param("id"), "err", err)
		h.writeError(c, "compose_services", pipeline.ErrComposeSource)
		return
	}
	references := map[string][]string{"environment": {request.EnvironmentID}}
	if request.Source != nil {
		if request.Source.Kind == "configuration" {
			references["delivery_variable"] = []string{request.Source.ConfigurationID}
		} else if request.Source.Kind == "repository" {
			if value, ok := c.Get(applicationResourceAccessKey); ok {
				if resource, shared := value.(pipeline.ApplicationResourceAccess); shared {
					references["repository"] = []string{resource.RepositoryID}
				}
			}
		}
	}
	if err := h.validateSharedApplicationResourceInputs(c, references); err != nil {
		h.writeError(c, "compose_services", err)
		return
	}
	result, err := h.service.PreviewComposeServices(pipelineRequestContext(c), c.Param("id"), request)
	if err != nil {
		h.writeError(c, "compose_services", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h pipelineHandler) detectComposeFile(c *gin.Context) {
	var request struct {
		Ref string `json:"ref" binding:"max=1024"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.WarnContext(c.Request.Context(), "Compose 文件检测请求无效", "operation", "compose_file_detect_bind", "application_id", c.Param("id"), "err", err)
		h.writeError(c, "compose_file_detect", pipeline.ErrComposeSource)
		return
	}
	if value, ok := c.Get(applicationResourceAccessKey); ok {
		if resource, shared := value.(pipeline.ApplicationResourceAccess); shared {
			if err := h.validateSharedApplicationResourceInputs(c, map[string][]string{"repository": {resource.RepositoryID}}); err != nil {
				h.writeError(c, "compose_file_detect", err)
				return
			}
		}
	}
	result, err := h.service.DetectRepositoryComposeFile(pipelineRequestContext(c), c.Param("id"), request.Ref)
	if err != nil {
		h.writeError(c, "compose_file_detect", err)
		return
	}
	c.JSON(http.StatusOK, result)
}
