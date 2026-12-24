package httpapi

import (
	"edo/internal/access"
	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/infrastructure"
	"edo/internal/model"
	"errors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"net/http"
	"slices"
)

// RegisterInfrastructureAuthorizationRoutes 由总路由装配独立服务，不修改部门基础设施管理接口。
func RegisterInfrastructureAuthorizationRoutes(group *gin.RouterGroup, service *infrastructure.Service, deps Dependencies) {
	h := infrastructureAuthorizationHandler{service, deps}
	group.GET("/projects/:id/infrastructure-authorization", requirePermission(deps.Access, deps.Logger, access.PermissionProjectResourceRead), h.get)
	group.PUT("/projects/:id/infrastructure-authorization", auditAction(deps.Audits, deps.Logger, access.PermissionProjectResourceAssign, "project_infrastructure_authorization"), requirePermission(deps.Access, deps.Logger, access.PermissionProjectResourceAssign), h.put)
	readHost := requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead)
	assign := requirePermission(deps.Access, deps.Logger, access.PermissionProjectResourceAssign)
	group.GET("/hosts/:id/project-authorization", readHost, assign, h.hostProjects)
	group.PUT("/hosts/:id/project-authorization", auditAction(deps.Audits, deps.Logger, access.PermissionProjectResourceAssign, "host_project_authorization"), readHost, assign, h.saveHostProjects)
	group.GET("/deployment-plans/infrastructure-options", h.candidates)
}

type infrastructureAuthorizationHandler struct {
	service *infrastructure.Service
	deps    Dependencies
}

func (h infrastructureAuthorizationHandler) fail(c *gin.Context, operation string, err error) {
	h.deps.Logger.WarnContext(c.Request.Context(), "项目基础设施授权请求失败", "operation", operation, "resource_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, infrastructure.ErrInvalid):
		writeError(c, 400, "infrastructure_authorization_invalid", infrastructure.ErrInvalid.Error())
	case errors.Is(err, infrastructure.ErrForbidden), errors.Is(err, infrastructure.ErrDenied), errors.Is(err, access.ErrAccessDelegationDenied):
		writeError(c, 403, "infrastructure_authorization_denied", infrastructure.ErrForbidden.Error())
	case errors.Is(err, infrastructure.ErrNotFound):
		writeError(c, 404, "infrastructure_authorization_not_found", infrastructure.ErrNotFound.Error())
	case errors.Is(err, infrastructure.ErrConflict):
		writeError(c, 409, "infrastructure_authorization_conflict", infrastructure.ErrConflict.Error())
	default:
		writeError(c, 503, "infrastructure_authorization_unavailable", infrastructure.ErrUnavailable.Error())
	}
}
func (h infrastructureAuthorizationHandler) get(c *gin.Context) {
	actor, _ := currentUser(c)
	result, err := h.service.Get(c.Request.Context(), c.Param("id"), actor)
	if err != nil {
		h.fail(c, "infrastructure_authorization_preview", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}
func (h infrastructureAuthorizationHandler) put(c *gin.Context) {
	var input infrastructure.Input
	if err := c.ShouldBindJSON(&input); err != nil {
		h.deps.Logger.WarnContext(c.Request.Context(), "基础设施授权参数无效", "operation", "infrastructure_authorization_bind", "err", err)
		h.fail(c, "infrastructure_authorization_bind", infrastructure.ErrInvalid)
		return
	}
	actor, _ := currentUser(c)
	err := h.service.Put(c.Request.Context(), c.Param("id"), actor, input, func(tx *gorm.DB, before infrastructure.Catalog, after infrastructure.Input) error {
		// 其他部门的待选主机不属于该项目，不写入项目审计。
		before.AdditionalHosts = nil
		return audit.NewService(tx).Record(c.Request.Context(), audit.RecordInput{ActorUserID: actor.ID, Action: access.PermissionProjectResourceAssign, ResourceType: "project_infrastructure_authorization", ResourceID: c.Param("id"), Result: model.AuditSucceeded, RequestID: requestIDFrom(c), ClientIP: c.ClientIP(), UserAgent: truncateText(c.Request.UserAgent(), 512), Metadata: map[string]any{"project_id": c.Param("id"), "before": before, "after": after}})
	})
	if err != nil {
		h.fail(c, "infrastructure_authorization_save", err)
		return
	}
	h.saved(c, []string{c.Param("id")})
}

func (h infrastructureAuthorizationHandler) hostProjects(c *gin.Context) {
	actor, _ := currentUser(c)
	result, err := h.service.GetHostProjects(c.Request.Context(), c.Param("id"), actor)
	if err != nil {
		h.fail(c, "host_projects_preview", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func (h infrastructureAuthorizationHandler) saveHostProjects(c *gin.Context) {
	var input infrastructure.HostProjectInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.deps.Logger.WarnContext(c.Request.Context(), "主机授权参数无效", "operation", "host_projects_bind", "host_id", c.Param("id"), "err", err)
		h.fail(c, "host_projects_bind", infrastructure.ErrInvalid)
		return
	}
	actor, _ := currentUser(c)
	hostID := c.Param("id")
	err := h.service.PutHostProjects(c.Request.Context(), hostID, actor, input, func(tx *gorm.DB, before infrastructure.HostProject) error {
		ctx := database.WithDepartmentScope(c.Request.Context(), database.DepartmentScope{UserID: actor.ID, DepartmentID: before.DepartmentID, ProjectID: before.ID})
		return audit.NewService(tx).Record(ctx, audit.RecordInput{
			ActorUserID: actor.ID, Action: access.PermissionProjectResourceAssign, ResourceType: "project_infrastructure_authorization",
			ResourceID: before.ID, Result: model.AuditSucceeded, RequestID: requestIDFrom(c), ClientIP: c.ClientIP(), UserAgent: truncateText(c.Request.UserAgent(), 512),
			Metadata: map[string]any{"project_id": before.ID, "host_id": hostID, "inherited": before.Inherited, "before": before.Selected, "after": !before.Selected},
		})
	})
	if err != nil {
		h.fail(c, "host_projects_save", err)
		return
	}
	h.saved(c, slices.Concat(input.Add, input.Remove))
}

func (h infrastructureAuthorizationHandler) saved(c *gin.Context, projectIDs []string) {
	c.Set(auditCommittedKey, true)
	// 策略版本全局同步一次，项目订阅仅通知实际变化的项目。
	if err := h.deps.Access.NotifyInfrastructureAuthorizationChanged(c.Request.Context(), projectIDs...); err != nil {
		h.deps.Logger.ErrorContext(c.Request.Context(), "基础设施授权已保存但策略通知失败", "operation", "infrastructure_authorization_notify", "project_ids", projectIDs, "err", err)
		c.JSON(202, gin.H{"saved": true, "message": "授权已保存，请重新读取当前权限"})
		return
	}
	if h.deps.Realtime != nil {
		for _, id := range projectIDs {
			h.deps.Realtime.Changed(c.Request.Context(), "projects", id)
		}
		h.deps.Realtime.Changed(c.Request.Context(), "deployment_plans", "")
	}
	c.Status(http.StatusNoContent)
}
func (h infrastructureAuthorizationHandler) candidates(c *gin.Context) {
	actor, _ := currentUser(c)
	result, err := h.service.Candidates(c.Request.Context(), actor)
	if err != nil {
		h.fail(c, "infrastructure_candidates", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, result)
}
