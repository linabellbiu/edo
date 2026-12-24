package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"edo/internal/pipeline"
)

func registerApplicationVersions(group *gin.RouterGroup, deps Dependencies, h pipelineHandler) {
	permission := func(name string) gin.HandlerFunc { return requirePermission(deps.Access, deps.Logger, name) }
	versions := group.Group("/applications/:id/versions", permission("application.read"), permission("deployment.read"), permission("pipeline_run.read"), permission("artifact.read"))
	versions.GET("", applicationProjectAccess(deps), h.applicationVersions)
	promotion := versions.Group("/:version_id/promotion", permission("workflow.read"), permission("pipeline_run.execute"))
	promotion.POST("/preview", applicationProjectAccess(deps), h.promoteVersion(true))
	promotion.POST("", auditAction(deps.Audits, deps.Logger, "application.version.promote", "pipeline_run"), applicationProjectAccess(deps), h.promoteVersion(false))
}

func (h pipelineHandler) applicationVersions(c *gin.Context) {
	before, err := strconv.ParseUint(c.DefaultQuery("before", "0"), 10, 63)
	if err != nil {
		h.logger.WarnContext(c.Request.Context(), "版本分页参数无效", "operation", "application_versions", "application_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_version_page", "版本分页参数无效")
		return
	}
	items, next, err := h.service.ListApplicationVersions(pipelineRequestContext(c), c.Param("id"), before)
	if err != nil {
		h.writeError(c, "application_versions", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"versions": items, "before": next})
}

func (h pipelineHandler) promoteVersion(previewOnly bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input pipeline.VersionPromotion
		if err := c.ShouldBindJSON(&input); err != nil {
			h.logger.WarnContext(c.Request.Context(), "制品晋级参数无效", "operation", "application_version_promote", "application_id", c.Param("id"), "err", err)
			writeError(c, http.StatusBadRequest, "invalid_promotion", "请选择目标流水线并确认晋级")
			return
		}
		actor, _ := currentUser(c)
		preview, run, err := h.service.PromoteVersion(pipelineRequestContext(c), c.Param("id"), c.Param("version_id"), actor.ID, input, previewOnly)
		if err != nil {
			for _, reason := range []error{pipeline.ErrPromotionUnavailable, pipeline.ErrPromotionTarget, pipeline.ErrPromotionChanged} {
				if errors.Is(err, reason) {
					h.logger.WarnContext(c.Request.Context(), "制品晋级校验失败", "operation", "application_version_promote", "application_id", c.Param("id"), "deployment_id", c.Param("version_id"), "workflow_id", input.WorkflowID, "err", err)
					writeError(c, http.StatusConflict, "promotion_unavailable", reason.Error())
					return
				}
			}
			h.writeError(c, "application_version_promote", err)
			return
		}
		if previewOnly {
			c.JSON(http.StatusOK, gin.H{"preview": preview})
			return
		}
		setAuditResourceID(c, run.ID)
		setAuditMetadata(c, map[string]any{"source_deployment_id": c.Param("version_id"), "artifact_id": preview.ArtifactID, "workflow_id": input.WorkflowID, "artifact_digest": preview.Digest})
		c.JSON(http.StatusOK, gin.H{"pipeline_run": run})
	}
}
