package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/applicationassignment"
	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/realtime"
)

type applicationAssignmentHandler struct {
	service *applicationassignment.Service
	logger  *slog.Logger
	bus     *realtime.Bus
}

func registerApplicationAssignmentRoutes(group *gin.RouterGroup, deps Dependencies) {
	h := applicationAssignmentHandler{service: deps.ApplicationAssignments, logger: deps.Logger, bus: deps.Realtime}
	permission := requirePermission(deps.Access, deps.Logger, access.PermissionApplicationAssign)
	group.GET("/applications/:id/project-assignments", permission, h.get)
	group.PUT("/applications/:id/project-assignments", auditAction(deps.Audits, deps.Logger, access.PermissionApplicationAssign, "application"), permission, h.set)
}

func (h applicationAssignmentHandler) get(c *gin.Context) {
	actor, _ := currentUser(c)
	result, err := h.service.Get(c.Request.Context(), c.Param("id"), actor)
	if err != nil {
		h.fail(c, "application_assignment_get", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h applicationAssignmentHandler) set(c *gin.Context) {
	var request struct {
		ProjectIDs []string `json:"project_ids" binding:"required,max=100,dive,required,max=36"`
		Revision   string   `json:"revision" binding:"required,len=64"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("应用分配参数无效", "operation", "application_assignment_bind", "application_id", c.Param("id"), "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_application_assignment", applicationassignment.ErrInvalid.Error())
		return
	}
	actor, _ := currentUser(c)
	input := applicationassignment.Input{ProjectIDs: request.ProjectIDs, Revision: request.Revision}
	input.Audit = func(tx *gorm.DB, change applicationassignment.Change) error {
		return audit.NewService(tx).Record(c.Request.Context(), audit.RecordInput{
			ActorUserID: actor.ID, Action: access.PermissionApplicationAssign, ResourceType: "application", ResourceID: change.ApplicationID,
			Result: model.AuditSucceeded, RequestID: requestIDFrom(c), ClientIP: c.ClientIP(), UserAgent: truncateText(c.Request.UserAgent(), 512),
			Metadata: map[string]any{"owner_project_id": change.OwnerProject.ID, "owner_department_id": change.OwnerProject.DepartmentID,
				"previous_access_project_ids": change.BeforeProjectIDs, "access_project_ids": change.AfterProjectIDs,
				"added_project_ids": change.AddedProjectIDs, "removed_project_ids": change.RemovedProjectIDs},
		})
	}
	result, change, err := h.service.Set(c.Request.Context(), c.Param("id"), actor, input)
	if err != nil {
		h.fail(c, "application_assignment_set", err)
		return
	}
	c.Set(auditCommittedKey, true)
	if h.bus != nil {
		scope, _ := database.DepartmentScopeFromContext(c.Request.Context())
		for _, project := range append([]applicationassignment.Project{change.OwnerProject}, change.AffectedProjects...) {
			if project.ID == "" || project.DepartmentID == "" {
				continue
			}
			scope.ProjectID, scope.DepartmentID = project.ID, project.DepartmentID
			ctx := database.WithDepartmentScope(c.Request.Context(), scope)
			for _, resource := range []string{"applications", "pipeline_runs", "deployments"} {
				h.bus.Changed(ctx, resource, "")
			}
		}
	}
	c.JSON(http.StatusOK, result)
}

func (h applicationAssignmentHandler) fail(c *gin.Context, operation string, err error) {
	scope, _ := database.DepartmentScopeFromContext(c.Request.Context())
	h.logger.Warn("应用项目分配失败", "operation", operation, "request_id", requestIDFrom(c), "application_id", c.Param("id"), "project_id", scope.ProjectID, "actor_id", scope.UserID, "err", err)
	switch {
	case errors.Is(err, applicationassignment.ErrInvalid):
		writeError(c, http.StatusBadRequest, "invalid_application_assignment", applicationassignment.ErrInvalid.Error())
	case errors.Is(err, applicationassignment.ErrNotFound):
		writeError(c, http.StatusNotFound, "application_assignment_not_found", applicationassignment.ErrNotFound.Error())
	case errors.Is(err, applicationassignment.ErrForbidden):
		writeError(c, http.StatusForbidden, "application_assignment_forbidden", applicationassignment.ErrForbidden.Error())
	case errors.Is(err, applicationassignment.ErrConflict):
		writeError(c, http.StatusConflict, "application_assignment_conflict", applicationassignment.ErrConflict.Error())
	default:
		writeInternalError(c)
	}
}
