package httpapi

import (
	"net/http"

	"edo/internal/pipeline"
	"github.com/gin-gonic/gin"
)

func (h pipelineHandler) linkWorkflowApplications(c *gin.Context) {
	var input struct {
		Revision uint64   `json:"revision" binding:"required"`
		Source   string   `json:"source_application_id" binding:"max=36"`
		Targets  []string `json:"application_ids" binding:"required,min=1,max=100,dive,required,max=36"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		h.logger.WarnContext(c.Request.Context(), "关联应用参数无效", "operation", "workflow_associate_bind", "workflow_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_workflow_association", "请选择要关联的应用并核对流水线版本")
		return
	}
	actor, _ := currentUser(c)
	id, err := h.service.LinkWorkflowApplications(pipelineRequestContext(c), actor.ID, pipeline.WorkflowReference{
		ID: c.Param("id"), Revision: input.Revision, ApplicationID: input.Source,
	}, input.Targets)
	if err != nil {
		h.writeError(c, "workflow_associate", err)
		return
	}
	setAuditResourceID(c, id)
	c.JSON(http.StatusOK, gin.H{"id": id})
}

func (h pipelineHandler) listWorkflowCatalog(c *gin.Context) {
	rows, err := h.service.ListWorkflowCatalog(pipelineRequestContext(c))
	if err != nil {
		h.logger.Error("读取流水线列表失败", "operation", "workflow_catalog_list", "err", err)
		writeError(c, http.StatusInternalServerError, "workflow_list_failed", pipeline.ErrWorkflowCatalogUnavailable.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"workflows": rows})
}

func (h pipelineHandler) listHostWorkflows(c *gin.Context) {
	rows, err := h.service.ListHostWorkflows(pipelineRequestContext(c))
	if err != nil {
		h.logger.ErrorContext(c.Request.Context(), "读取主机关联流水线失败", "operation", "host_workflows_list", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusInternalServerError, "host_workflows_unavailable", pipeline.ErrHostWorkflowsUnavailable.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"host_workflows": rows})
}
