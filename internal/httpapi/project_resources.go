package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/projectresource"
)

type projectResourceHandler struct{ deps Dependencies }

const (
	projectResourcesPath           = "/projects/:id/resources"
	projectResourceAssociationPath = projectResourcesPath + "/:kind/:resourceID/association"
)

func registerProjectResourceRoutes(group *gin.RouterGroup, deps Dependencies) {
	h := projectResourceHandler{deps}
	group.GET(projectResourcesPath, requirePermission(deps.Access, deps.Logger, access.PermissionProjectResourceRead), h.list)
	group.PUT(projectResourceAssociationPath, auditAction(deps.Audits, deps.Logger, access.PermissionProjectResourceAssign, "project_resource"), requirePermission(deps.Access, deps.Logger, access.PermissionProjectResourceAssign), h.set)
}

func (h projectResourceHandler) available(c *gin.Context) bool {
	if h.deps.ProjectResources != nil {
		return true
	}
	h.deps.Logger.ErrorContext(c.Request.Context(), "项目资源服务未就绪", "operation", "project_resource_service", "project_id", c.Param("id"))
	writeError(c, http.StatusServiceUnavailable, "project_resources_unavailable", "项目资源管理暂不可用，请稍后重试")
	return false
}

func (h projectResourceHandler) list(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var input struct {
		Kind           string `form:"kind" binding:"max=64"`
		Search         string `form:"q" binding:"max=256"`
		Page           int    `form:"page" binding:"min=0,max=1000000"`
		PageSize       int    `form:"page_size" binding:"min=0,max=100"`
		IncludeRemoved bool   `form:"include_removed"`
	}
	if err := c.ShouldBindQuery(&input); err != nil {
		h.deps.Logger.WarnContext(c.Request.Context(), "项目资源筛选参数无效", "operation", "project_resources_query_bind", "project_id", c.Param("id"), "err", err)
		h.fail(c, "project_resources_query", projectresource.ErrInvalid)
		return
	}
	actor, _ := currentUser(c)
	result, err := h.deps.ProjectResources.List(c.Request.Context(), c.Param("id"), actor, projectresource.Query{Kind: input.Kind, Search: input.Search, Page: input.Page, PageSize: input.PageSize, IncludeRemoved: input.IncludeRemoved})
	if err != nil {
		h.fail(c, "project_resources_list", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h projectResourceHandler) set(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var request struct {
		Associated *bool  `json:"associated" binding:"required"`
		Revision   string `json:"revision" binding:"required,len=64"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		h.deps.Logger.WarnContext(c.Request.Context(), "项目资源关联参数无效", "operation", "project_resource_bind", "project_id", c.Param("id"), "resource_id", c.Param("resourceID"), "err", err)
		h.fail(c, "project_resource_bind", projectresource.ErrInvalid)
		return
	}
	actor, _ := currentUser(c)
	input := projectresource.Input{Associated: *request.Associated, Revision: request.Revision}
	input.Audit = func(tx *gorm.DB, change projectresource.Change) error {
		return audit.NewService(tx).Record(c.Request.Context(), audit.RecordInput{
			ActorUserID: actor.ID, Action: access.PermissionProjectResourceAssign, ResourceType: change.Kind, ResourceID: change.ResourceID,
			Result: model.AuditSucceeded, RequestID: requestIDFrom(c), ClientIP: c.ClientIP(), UserAgent: truncateText(c.Request.UserAgent(), 512),
			Metadata: map[string]any{"project_id": change.ProjectID, "owner_project_id": change.OwnerProjectID, "before_association": change.BeforeAssociation, "after_association": change.AfterAssociation, "removed_assignment_id": change.RemovedAssignmentID},
		})
	}
	item, change, err := h.deps.ProjectResources.SetAssociation(c.Request.Context(), c.Param("id"), c.Param("kind"), c.Param("resourceID"), actor, input)
	if err != nil {
		h.fail(c, "project_resource_association", err)
		return
	}
	c.Set(auditCommittedKey, true)
	if h.deps.Realtime != nil {
		ctx := c.Request.Context()
		h.deps.Realtime.Changed(ctx, "project_resources", change.ProjectID)
		topics := map[string]string{"application": "applications", "repository": "repositories", "workflow_template": "workflows", "build_plan": "build_plans", "image_registry": "image_registries", "deployment_plan": "deployment_plans", "release_plan": "release_plans", "delivery_variable": "delivery_variables", "application_database": "application_databases", "environment": "environments", "host": "hosts", "cluster": "kubernetes_clusters", "docker_endpoint": "docker_endpoints", "notification_channel": "notification_channels", "dns_provider_account": "dns", "dns_domain": "dns"}
		if change.RemovedAssignmentID != "" {
			// 收回分配只刷新当前项目应用目录，目标项目不持有来源应用的运行记录。
			h.deps.Realtime.Changed(ctx, "applications", "")
		} else if topic := topics[change.Kind]; topic != "" {
			h.deps.Realtime.Changed(ctx, topic, change.ResourceID)
		}
		if change.Kind == "application" && change.RemovedAssignmentID == "" {
			for _, topic := range []string{"pipeline_runs", "deployments"} {
				h.deps.Realtime.Changed(ctx, topic, "")
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"resource": item})
}

func (h projectResourceHandler) fail(c *gin.Context, operation string, err error) {
	scope, _ := database.DepartmentScopeFromContext(c.Request.Context())
	h.deps.Logger.WarnContext(c.Request.Context(), "项目资源管理失败", "operation", operation, "project_id", c.Param("id"), "resource_kind", c.Param("kind"), "resource_id", c.Param("resourceID"), "actor_id", scope.UserID, "err", err)
	switch {
	case errors.Is(err, projectresource.ErrInvalid):
		writeError(c, http.StatusBadRequest, "invalid_project_resource", projectresource.ErrInvalid.Error())
	case errors.Is(err, projectresource.ErrNotFound):
		writeError(c, http.StatusNotFound, "project_resource_not_found", projectresource.ErrNotFound.Error())
	case errors.Is(err, projectresource.ErrForbidden), errors.Is(err, access.ErrAccessDelegationDenied):
		writeError(c, http.StatusForbidden, "project_resource_forbidden", projectresource.ErrForbidden.Error())
	case errors.Is(err, projectresource.ErrConflict):
		writeError(c, http.StatusConflict, "project_resource_conflict", projectresource.ErrConflict.Error())
	default:
		writeError(c, http.StatusServiceUnavailable, "project_resource_unavailable", projectresource.ErrUnavailable.Error())
	}
}
