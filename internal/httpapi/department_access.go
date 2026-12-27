package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/department"
)

type departmentAccessRequest struct {
	RoleIDs             []string                  `json:"role_ids" binding:"required,max=100,dive,required,max=36"`
	PermissionOverrides setUserPermissionsRequest `json:"permission_overrides"`
	Revision            string                    `json:"revision" binding:"required,max=64"`
}

func (h accessHandler) departmentAccess(c *gin.Context) {
	actor, _ := currentUser(c)
	item, err := h.access.DepartmentAccess(c.Request.Context(), actor, c.Param("id"))
	if err != nil {
		h.writeDepartmentAccessError(c, "department_access", err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (h accessHandler) setDepartmentAccess(c *gin.Context) {
	var req departmentAccessRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.logger.Warn("部门权限请求无效", "operation", "department_access_bind", "request_id", requestIDFrom(c), "department_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_department_access", access.ErrInvalidDepartmentAccess.Error())
		return
	}
	actor, _ := currentUser(c)
	item, err := h.access.SetDepartmentAccess(c.Request.Context(), actor, c.Param("id"), access.DepartmentAccess{
		RoleIDs: req.RoleIDs, Revision: req.Revision,
		PermissionOverrides: access.UserPermissionOverrides{Allow: req.PermissionOverrides.Allow, Deny: req.PermissionOverrides.Deny},
	})
	if item != nil {
		setAuditMetadata(c, map[string]any{
			"saved": true, "role_count": len(item.RoleIDs), "allow_count": len(item.PermissionOverrides.Allow), "deny_count": len(item.PermissionOverrides.Deny),
		})
	}
	if err != nil {
		h.writeDepartmentAccessError(c, "department_access_update", err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (h accessHandler) writeDepartmentAccessError(c *gin.Context, operation string, err error) {
	h.logger.Warn("部门权限操作失败", "operation", operation, "request_id", requestIDFrom(c), "department_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, access.ErrAccessDelegationDenied):
		writeError(c, http.StatusForbidden, "access_delegation_denied", "当前账号不能管理部门权限")
	case errors.Is(err, department.ErrDepartmentNotFound):
		writeError(c, http.StatusNotFound, "department_not_found", department.ErrDepartmentNotFound.Error())
	case errors.Is(err, access.ErrInvalidDepartmentAccess):
		writeError(c, http.StatusBadRequest, "invalid_department_access", access.ErrInvalidDepartmentAccess.Error())
	case errors.Is(err, access.ErrDepartmentAccessConflict):
		writeError(c, http.StatusConflict, "department_access_conflict", access.ErrDepartmentAccessConflict.Error())
	case errors.Is(err, access.ErrDepartmentAccessSyncDisabled):
		writeError(c, http.StatusConflict, "department_access_saved_members_disabled", access.ErrDepartmentAccessSyncDisabled.Error())
	case errors.Is(err, access.ErrDepartmentAccessSyncUnsafe):
		writeError(c, http.StatusInternalServerError, "department_access_saved_sync_unsafe", access.ErrDepartmentAccessSyncUnsafe.Error())
	default:
		writeInternalError(c)
	}
}
