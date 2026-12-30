package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/account"
	"edo/internal/audit"
	"edo/internal/department"
)

type accessHandler struct {
	accounts    *account.Service
	access      *access.Service
	audits      *audit.Service
	departments *department.Service
	logger      *slog.Logger
}

type createUserRequest struct {
	Username     string   `json:"username" binding:"required,max=32"`
	Nickname     string   `json:"nickname" binding:"max=64"`
	Password     string   `json:"password" binding:"required,max=512"`
	DepartmentID string   `json:"department_id" binding:"max=36"`
	RoleIDs      []string `json:"role_ids" binding:"max=100,dive,max=36"`
}

type setUserDepartmentRequest struct {
	DepartmentID string `json:"department_id" binding:"required,max=36"`
}

type setUserStatusRequest struct {
	Active *bool `json:"active" binding:"required"`
}

type setUserRolesRequest struct {
	RoleIDs []string `json:"role_ids" binding:"max=100,dive,max=36"`
}

// 权限集合统一最多 512 项，覆盖完整目录并保留有界增长空间；角色个数仍限制为 100。
type setUserPermissionsRequest struct {
	Allow []string `json:"allow" binding:"max=512,dive,max=96"`
	Deny  []string `json:"deny" binding:"max=512,dive,max=96"`
}

type setUserAccessRequest struct {
	RoleIDs *[]string `json:"role_ids" binding:"required,max=100,dive,max=36"`
	// 省略项目时保留个人直授，空数组仅清空个人直授。旧快照须与本次选择一起提交。
	ProjectIDs         *[]string `json:"project_ids" binding:"required_with=PreviousProjectIDs,omitempty,max=200,dive,max=36"`
	PreviousProjectIDs *[]string `json:"previous_project_ids" binding:"omitempty,max=200,dive,required,max=36"`
	Allow              *[]string `json:"allow" binding:"required,max=512,dive,max=96"`
	Deny               *[]string `json:"deny" binding:"required,max=512,dive,max=96"`
}

type roleRequest struct {
	Name        string   `json:"name" binding:"required,max=64"`
	DisplayName string   `json:"display_name" binding:"required,max=64"`
	Description string   `json:"description" binding:"max=255"`
	Permissions []string `json:"permissions" binding:"max=512,dive,max=96"`
}

type roleBasicRequest struct {
	Name        string `json:"name" binding:"required,max=64"`
	DisplayName string `json:"display_name" binding:"required,max=64"`
	Description string `json:"description" binding:"max=255"`
}

type rolePermissionsRequest struct {
	Permissions *[]string `json:"permissions" binding:"required,max=512,dive,max=96"`
}

type listedRoleResponse struct {
	access.RoleWithPermissions
	InUse              bool   `json:"in_use"`
	VisibleMemberCount *int64 `json:"visible_member_count,omitempty"`
}

type managedUserResponse struct {
	userResponse
	IsActive                     bool                           `json:"is_active"`
	RoleIDs                      []string                       `json:"role_ids"`
	InheritedRoleIDs             []string                       `json:"inherited_role_ids"`
	InheritedPermissionOverrides access.UserPermissionOverrides `json:"inherited_permission_overrides"`
	ProjectIDs                   []string                       `json:"project_ids"`
	InheritedProjectIDs          []string                       `json:"inherited_project_ids"`
	PermissionOverrides          access.UserPermissionOverrides `json:"permission_overrides"`
	EffectivePermissions         []string                       `json:"effective_permissions"`
}

type listedUserResponse struct {
	managedUserResponse
	RoleNames        map[string]string `json:"role_names"`
	CanResetPassword bool              `json:"can_reset_password"`
}

func (h accessHandler) listUsers(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if c.Query("view") == "members" {
		users, err := h.accounts.ListMemberSummaries(c.Request.Context(), limit, offset)
		if err != nil {
			h.logger.Error("查询部门成员失败", "operation", "user_member_list", "request_id", requestIDFrom(c), "limit", limit, "offset", offset, "err", err)
			writeInternalError(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{"users": users})
		return
	}
	users, err := h.accounts.List(c.Request.Context(), limit, offset)
	if err != nil {
		h.logger.Error("查询用户列表失败", "operation", "user_list", "request_id", requestIDFrom(c), "err", err)
		writeInternalError(c)
		return
	}
	result := make([]listedUserResponse, 0, len(users))
	roleIDsToLoad := []string{}
	seenRoleIDs := map[string]bool{}
	departmentNames := map[string]string{}
	if h.departments != nil {
		items, departmentErr := h.departments.List(c.Request.Context())
		if departmentErr != nil {
			h.logger.Error("查询用户所属部门失败", "operation", "user_list_departments", "request_id", requestIDFrom(c), "err", departmentErr)
			writeInternalError(c)
			return
		}
		for i := range items {
			departmentNames[items[i].ID] = items[i].Name
		}
	}
	actor, _ := currentUser(c)
	directory, err := h.access.UserDirectoryAccess(c.Request.Context(), actor, users)
	if err != nil {
		h.logger.Error("查询用户授权信息失败", "operation", "user_list_access", "request_id", requestIDFrom(c), "err", err)
		writeInternalError(c)
		return
	}
	for i := range users {
		entry := directory[users[i].ID]
		effective, err := h.access.UserPermissions(c.Request.Context(), &users[i])
		if err != nil {
			h.logger.Error("查询用户有效权限失败", "operation", "user_list_effective_permissions", "request_id", requestIDFrom(c), "user_id", users[i].ID, "err", err)
			writeInternalError(c)
			return
		}
		userView := toUserResponse(&users[i])
		userView.DepartmentName = departmentNames[users[i].DepartmentID]
		result = append(result, listedUserResponse{managedUserResponse: managedUserResponse{
			userResponse: userView, IsActive: users[i].IsActive, RoleIDs: entry.RoleIDs, ProjectIDs: entry.ProjectIDs, InheritedProjectIDs: entry.InheritedProjectIDs,
			InheritedRoleIDs: entry.InheritedRoleIDs, InheritedPermissionOverrides: entry.InheritedOverrides,
			PermissionOverrides: entry.Overrides, EffectivePermissions: effective,
		}, CanResetPassword: entry.CanResetPassword})
		for _, roleID := range slices.Concat(entry.RoleIDs, entry.InheritedRoleIDs) {
			if !seenRoleIDs[roleID] {
				seenRoleIDs[roleID] = true
				roleIDsToLoad = append(roleIDsToLoad, roleID)
			}
		}
	}
	roleNames, err := h.access.RoleDisplayNames(c.Request.Context(), roleIDsToLoad)
	if err != nil {
		h.logger.Error("查询用户角色名称失败", "operation", "user_list_role_names", "request_id", requestIDFrom(c), "role_count", len(roleIDsToLoad), "err", err)
		writeInternalError(c)
		return
	}
	for i := range result {
		result[i].RoleNames = make(map[string]string, len(result[i].RoleIDs))
		for _, roleID := range slices.Concat(result[i].RoleIDs, result[i].InheritedRoleIDs) {
			if name, ok := roleNames[roleID]; ok {
				result[i].RoleNames[roleID] = name
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"users": result})
}

func (h accessHandler) createUser(c *gin.Context) {
	var request createUserRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("创建用户请求参数无效", "operation", "user_create_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", "用户信息格式无效")
		return
	}
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("创建用户时缺少当前操作者", "operation", "user_create_actor", "request_id", requestIDFrom(c))
		writeInternalError(c)
		return
	}
	if request.DepartmentID == "" {
		request.DepartmentID = actor.DepartmentID
	}
	if !actor.IsSuperuser && actor.DepartmentID != request.DepartmentID {
		h.logger.Warn("拒绝跨部门创建用户", "operation", "user_create_department", "request_id", requestIDFrom(c), "department_id", request.DepartmentID)
		writeError(c, http.StatusForbidden, "department_scope_denied", "只能在当前所属部门创建用户")
		return
	}
	departmentName := ""
	if h.departments != nil {
		departmentView, err := h.departments.Get(c.Request.Context(), request.DepartmentID)
		if err != nil || !departmentView.IsActive {
			h.logger.Warn("创建用户选择的部门不可用", "operation", "user_create_department", "request_id", requestIDFrom(c), "department_id", request.DepartmentID, "err", err)
			writeError(c, http.StatusBadRequest, "invalid_department", "请选择有效的启用部门")
			return
		}
		departmentName = departmentView.Name
	}
	created, err := h.access.CreateUserInDepartmentAs(c.Request.Context(), actor, request.Username, request.Nickname, request.Password, request.DepartmentID, request.RoleIDs)
	syncPending := errors.Is(err, access.ErrUserCreatedSyncPending)
	if err != nil && !syncPending {
		h.logger.Warn("创建用户失败", "operation", "user_create", "request_id", requestIDFrom(c), "username", request.Username, "err", err)
		switch {
		case errors.Is(err, account.ErrUsernameExists):
			writeError(c, http.StatusConflict, "username_exists", account.ErrUsernameExists.Error())
		case errors.Is(err, account.ErrInvalidUser):
			writeError(c, http.StatusBadRequest, "invalid_user", "用户名或昵称格式无效")
		case errors.Is(err, account.ErrInvalidPassword):
			writeError(c, http.StatusBadRequest, "invalid_password", err.Error())
		case errors.Is(err, access.ErrInvalidUserRoles):
			writeError(c, http.StatusBadRequest, "invalid_roles", access.ErrInvalidUserRoles.Error())
		case errors.Is(err, access.ErrAccessDelegationDenied):
			writeError(c, http.StatusForbidden, "access_delegation_denied", access.ErrAccessDelegationDenied.Error())
		default:
			writeInternalError(c)
		}
		return
	}
	setAuditResourceID(c, created.ID)
	response := gin.H{"user": managedUserResponse{
		userResponse: func() userResponse {
			value := toUserResponse(created.User)
			value.DepartmentName = departmentName
			return value
		}(), IsActive: created.IsActive, RoleIDs: request.RoleIDs, ProjectIDs: []string{}, InheritedProjectIDs: created.InheritedProjectIDs,
		InheritedRoleIDs: created.InheritedRoleIDs, InheritedPermissionOverrides: created.InheritedOverrides,
		PermissionOverrides: access.UserPermissionOverrides{Allow: []string{}, Deny: []string{}}, EffectivePermissions: []string{},
	}}
	if syncPending {
		h.logger.Warn("用户已创建但权限策略同步尚未完成", "operation", "user_create_sync_pending", "request_id", requestIDFrom(c), "user_id", created.ID, "err", err)
		response["warning"] = access.ErrUserCreatedSyncPending.Error()
		response["warning_code"] = "user_created_sync_pending"
	}
	c.JSON(http.StatusCreated, response)
}

func (h accessHandler) setUserDepartment(c *gin.Context) {
	var request setUserDepartmentRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("调整用户部门请求参数无效", "operation", "user_department_bind", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_department", "请选择有效的部门")
		return
	}
	actor, _ := currentUser(c)
	if actor == nil || !actor.IsSuperuser {
		h.logger.Warn("拒绝非超级管理员调整用户部门", "operation", "user_department_denied", "request_id", requestIDFrom(c), "user_id", c.Param("id"))
		writeError(c, http.StatusForbidden, "department_scope_denied", "只有超级管理员可以调整用户所属部门")
		return
	}
	if err := h.access.SetUserDepartment(c.Request.Context(), h.accounts, c.Param("id"), request.DepartmentID); err != nil {
		h.logger.Warn("调整用户部门失败", "operation", "user_department_update", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "department_id", request.DepartmentID, "err", err)
		switch {
		case errors.Is(err, access.ErrProjectAuthorizationSync):
			writeError(c, http.StatusServiceUnavailable, "project_authorization_unavailable", access.ErrProjectAuthorizationSync.Error())
		case errors.Is(err, account.ErrUserNotFound):
			writeError(c, http.StatusNotFound, "user_not_found", account.ErrUserNotFound.Error())
		case errors.Is(err, account.ErrSuperuserImmutable):
			writeError(c, http.StatusConflict, "superuser_immutable", account.ErrSuperuserImmutable.Error())
		case errors.Is(err, account.ErrUserCredentialUsed):
			writeError(c, http.StatusConflict, "user_credential_in_use", account.ErrUserCredentialUsed.Error())
		case errors.Is(err, account.ErrInvalidUser):
			writeError(c, http.StatusBadRequest, "invalid_department", "请选择有效的启用部门")
		default:
			writeInternalError(c)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

func (h accessHandler) resetUserPassword(c *gin.Context) {
	var request struct {
		NewPassword string `json:"new_password" binding:"required,max=128"`
	}
	target := projectAuditUUID(c.Param("id"))
	setAuditResourceID(c, target)
	if target == "" {
		h.logger.Warn("修改密码的用户标识无效", "operation", "user_password_reset_target", "request_id", requestIDFrom(c), "err", account.ErrInvalidUser)
		writeError(c, http.StatusBadRequest, "invalid_user", "请选择有效的用户")
		return
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("修改用户密码参数无效", "operation", "user_password_reset_bind", "request_id", requestIDFrom(c), "user_id", target, "err", err)
		writeError(c, http.StatusBadRequest, "invalid_password_request", "请输入新密码，最多 128 个字符")
		return
	}
	actor, _ := currentUser(c)
	err := h.access.ResetUserPassword(c.Request.Context(), actor, target, request.NewPassword, audit.RecordInput{
		RequestID: requestIDFrom(c), ClientIP: c.ClientIP(), UserAgent: truncateText(c.Request.UserAgent(), 512),
	})
	if err != nil {
		h.logger.Warn("修改用户密码失败", "operation", "user_password_reset", "request_id", requestIDFrom(c), "user_id", target, "err", err)
		switch {
		case errors.Is(err, access.ErrUserPasswordDenied):
			writeError(c, http.StatusForbidden, "user_password_denied", access.ErrUserPasswordDenied.Error())
		case errors.Is(err, account.ErrInvalidPassword):
			writeError(c, http.StatusBadRequest, "invalid_new_password", err.Error())
		default:
			writeInternalError(c)
		}
		return
	}
	c.Set(auditCommittedKey, true)
	c.Status(http.StatusNoContent)
}

func (h accessHandler) setUserStatus(c *gin.Context) {
	var request setUserStatusRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		h.logger.Warn("修改用户状态请求参数无效", "operation", "user_status_bind", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", "用户状态格式无效")
		return
	}
	actor, _ := currentUser(c)
	if actor != nil && actor.ID == c.Param("id") && !*request.Active {
		h.logger.Warn("用户尝试停用自身账户", "operation", "user_status_self", "request_id", requestIDFrom(c), "user_id", actor.ID)
		writeError(c, http.StatusConflict, "cannot_disable_self", "不能停用当前登录账户")
		return
	}
	if err := h.accounts.SetActive(c.Request.Context(), c.Param("id"), *request.Active); err != nil {
		h.logger.Warn("修改用户状态失败", "operation", "user_status", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "err", err)
		switch {
		case errors.Is(err, account.ErrUserNotFound):
			writeError(c, http.StatusNotFound, "user_not_found", account.ErrUserNotFound.Error())
		case errors.Is(err, account.ErrSuperuserImmutable):
			writeError(c, http.StatusConflict, "superuser_immutable", account.ErrSuperuserImmutable.Error())
		default:
			writeInternalError(c)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

func (h accessHandler) deleteUser(c *gin.Context) {
	actor, _ := currentUser(c)
	if actor != nil && actor.ID == c.Param("id") {
		h.logger.Warn("用户尝试删除当前登录账户", "operation", "user_delete_self", "request_id", requestIDFrom(c), "user_id", actor.ID)
		writeError(c, http.StatusConflict, "cannot_delete_self", "不能删除当前登录账户")
		return
	}
	if err := h.access.DeleteUser(c.Request.Context(), c.Param("id")); err != nil {
		h.logger.Warn("删除用户失败", "operation", "user_delete", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "err", err)
		switch {
		case errors.Is(err, account.ErrUserNotFound):
			writeError(c, http.StatusNotFound, "user_not_found", account.ErrUserNotFound.Error())
		case errors.Is(err, account.ErrSuperuserImmutable):
			writeError(c, http.StatusConflict, "superuser_immutable", "超级管理员不能删除")
		case errors.Is(err, account.ErrUserCredentialUsed):
			writeError(c, http.StatusConflict, "user_credential_in_use", account.ErrUserCredentialUsed.Error())
		default:
			writeInternalError(c)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

func (h accessHandler) setUserRoles(c *gin.Context) {
	var request setUserRolesRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("配置用户角色请求参数无效", "operation", "user_roles_bind", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", access.ErrInvalidUserRoles.Error())
		return
	}
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("配置用户角色时缺少当前操作者", "operation", "user_roles_actor", "request_id", requestIDFrom(c), "user_id", c.Param("id"))
		writeInternalError(c)
		return
	}
	if err := h.access.SetUserRolesAs(c.Request.Context(), actor, c.Param("id"), request.RoleIDs); err != nil {
		h.logger.Warn("配置用户角色失败", "operation", "user_roles", "request_id", requestIDFrom(c), "actor_user_id", actor.ID, "user_id", c.Param("id"), "err", err)
		h.writeUserAccessError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h accessHandler) setUserPermissions(c *gin.Context) {
	var request setUserPermissionsRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("配置用户权限请求参数无效", "operation", "user_permissions_bind", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", access.ErrInvalidUserPermissions.Error())
		return
	}
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("配置用户权限时缺少当前操作者", "operation", "user_permissions_actor", "request_id", requestIDFrom(c), "user_id", c.Param("id"))
		writeInternalError(c)
		return
	}
	if err := h.access.SetUserPermissionsAs(c.Request.Context(), actor, c.Param("id"), access.UserPermissionOverrides{
		Allow: request.Allow, Deny: request.Deny,
	}); err != nil {
		h.logger.Warn("配置用户权限失败", "operation", "user_permissions", "request_id", requestIDFrom(c), "actor_user_id", actor.ID, "user_id", c.Param("id"), "err", err)
		h.writeUserAccessError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h accessHandler) setUserAccess(c *gin.Context) {
	var request setUserAccessRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("配置用户访问权限请求参数无效", "operation", "user_access_bind", "request_id", requestIDFrom(c), "user_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", "用户角色或权限配置格式无效")
		return
	}
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("配置用户访问权限时缺少当前操作者", "operation", "user_access_actor", "request_id", requestIDFrom(c), "user_id", c.Param("id"))
		writeInternalError(c)
		return
	}
	if err := h.access.SetUserAccessWithProjectSnapshotAs(c.Request.Context(), actor, c.Param("id"), *request.RoleIDs, request.PreviousProjectIDs, request.ProjectIDs, access.UserPermissionOverrides{
		Allow: *request.Allow, Deny: *request.Deny,
	}); err != nil {
		h.logger.Warn("配置用户访问权限失败", "operation", "user_access_update", "request_id", requestIDFrom(c), "actor_user_id", actor.ID, "user_id", c.Param("id"), "err", err)
		h.writeUserAccessError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h accessHandler) writeUserAccessError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, account.ErrUserNotFound):
		writeError(c, http.StatusNotFound, "user_not_found", account.ErrUserNotFound.Error())
	case errors.Is(err, account.ErrSuperuserImmutable):
		writeError(c, http.StatusConflict, "superuser_immutable", "超级管理员不需要配置角色或权限")
	case errors.Is(err, access.ErrSelfAccessUpdate):
		writeError(c, http.StatusForbidden, "self_access_update_denied", access.ErrSelfAccessUpdate.Error())
	case errors.Is(err, access.ErrAccessDelegationDenied):
		writeError(c, http.StatusForbidden, "access_delegation_denied", access.ErrAccessDelegationDenied.Error())
	case errors.Is(err, access.ErrInvalidUserRoles):
		writeError(c, http.StatusBadRequest, "invalid_roles", access.ErrInvalidUserRoles.Error())
	case errors.Is(err, access.ErrInvalidUserPermissions):
		writeError(c, http.StatusBadRequest, "invalid_user_permissions", access.ErrInvalidUserPermissions.Error())
	case errors.Is(err, access.ErrUserProjectInvalid):
		writeError(c, http.StatusBadRequest, "invalid_user_projects", access.ErrUserProjectInvalid.Error())
	case errors.Is(err, access.ErrProjectAuthorizationConflict):
		writeError(c, http.StatusConflict, "user_projects_conflict", access.ErrProjectAuthorizationConflict.Error())
	case errors.Is(err, access.ErrProjectLastOwner):
		writeError(c, http.StatusConflict, "project_last_owner", access.ErrProjectLastOwner.Error())
	case errors.Is(err, access.ErrUserAccessSyncDisabled):
		writeError(c, http.StatusConflict, "user_access_saved_target_disabled", access.ErrUserAccessSyncDisabled.Error())
	case errors.Is(err, access.ErrUserAccessSyncUnsafe):
		writeError(c, http.StatusInternalServerError, "user_access_saved_sync_unsafe", "访问配置已保存，但系统未能确认旧权限已失效，请立即联系系统管理员且不要重复提交")
	default:
		writeInternalError(c)
	}
}

func (h accessHandler) listRoles(c *gin.Context) {
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("查询角色列表时缺少当前用户", "operation", "role_list_context", "request_id", requestIDFrom(c))
		writeInternalError(c)
		return
	}
	canReadUsers, err := h.access.HasPermission(c.Request.Context(), actor, access.PermissionUserRead)
	if err != nil {
		h.logger.Error("查询角色成员计数权限失败", "operation", "role_list_member_permission", "request_id", requestIDFrom(c), "user_id", actor.ID, "err", err)
		writeInternalError(c)
		return
	}
	roles, err := h.access.ListRoles(c.Request.Context())
	if err != nil {
		h.logger.Error("查询角色列表失败", "operation", "role_list", "request_id", requestIDFrom(c), "err", err)
		writeInternalError(c)
		return
	}
	result := make([]listedRoleResponse, 0, len(roles))
	for i := range roles {
		item := listedRoleResponse{RoleWithPermissions: roles[i], InUse: roles[i].InUse}
		if canReadUsers {
			count := roles[i].VisibleMemberCount
			item.VisibleMemberCount = &count
		}
		result = append(result, item)
	}
	c.JSON(http.StatusOK, gin.H{"roles": result})
}

func (h accessHandler) createRole(c *gin.Context) {
	var request roleRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("创建角色请求参数无效", "operation", "role_create_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", access.ErrInvalidRole.Error())
		return
	}
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("创建角色时缺少当前用户", "operation", "role_create_context", "request_id", requestIDFrom(c))
		writeInternalError(c)
		return
	}
	role, err := h.access.CreateRoleAs(c.Request.Context(), actor, toRoleInput(request))
	syncPending := errors.Is(err, access.ErrRoleCreatedSyncPending)
	if err != nil && !syncPending {
		h.writeRoleError(c, "role_create", err)
		return
	}
	setAuditResourceID(c, role.ID)
	response := gin.H{"role": role}
	if syncPending {
		h.logger.Warn("角色已创建但权限策略同步尚未完成", "operation", "role_create_sync_pending", "request_id", requestIDFrom(c), "role_id", role.ID, "err", err)
		response["warning"] = access.ErrRoleCreatedSyncPending.Error()
		response["warning_code"] = "role_created_sync_pending"
	}
	c.JSON(http.StatusCreated, response)
}

func (h accessHandler) updateRole(c *gin.Context) {
	var request roleRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("更新角色请求参数无效", "operation", "role_update_bind", "request_id", requestIDFrom(c), "role_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", access.ErrInvalidRole.Error())
		return
	}
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("更新角色时缺少当前用户", "operation", "role_update_context", "request_id", requestIDFrom(c), "role_id", c.Param("id"))
		writeInternalError(c)
		return
	}
	role, err := h.access.UpdateRoleAs(c.Request.Context(), actor, c.Param("id"), toRoleInput(request))
	if err != nil {
		h.writeRoleError(c, "role_update", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"role": role})
}

func (h accessHandler) updateRoleBasic(c *gin.Context) {
	var request roleBasicRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("更新角色基本信息请求参数无效", "operation", "role_basic_update_bind", "request_id", requestIDFrom(c), "role_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", access.ErrInvalidRole.Error())
		return
	}
	role, err := h.access.UpdateRoleBasic(c.Request.Context(), c.Param("id"), access.RoleBasicInput{
		Name: request.Name, DisplayName: request.DisplayName, Description: request.Description,
	})
	if err != nil {
		h.writeRoleError(c, "role_basic_update", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"role": role})
}

func (h accessHandler) updateRolePermissions(c *gin.Context) {
	var request rolePermissionsRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Permissions == nil {
		h.logger.Warn("更新角色权限请求参数无效", "operation", "role_permissions_update_bind", "request_id", requestIDFrom(c), "role_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_request", access.ErrInvalidPermission.Error())
		return
	}
	actor, ok := currentUser(c)
	if !ok {
		h.logger.Error("更新角色权限时缺少当前用户", "operation", "role_permissions_update_context", "request_id", requestIDFrom(c), "role_id", c.Param("id"))
		writeInternalError(c)
		return
	}
	role, err := h.access.UpdateRolePermissionsAs(c.Request.Context(), actor, c.Param("id"), *request.Permissions)
	if err != nil {
		h.writeRoleError(c, "role_permissions_update", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"role": role})
}

func (h accessHandler) deleteRole(c *gin.Context) {
	if err := h.access.DeleteRole(c.Request.Context(), c.Param("id")); err != nil {
		if errors.Is(err, access.ErrRoleDeletedSyncPending) {
			h.logger.Warn("角色已删除但权限策略同步尚未完成", "operation", "role_delete_sync_pending", "request_id", requestIDFrom(c), "role_id", c.Param("id"), "err", err)
			c.JSON(http.StatusAccepted, gin.H{
				"warning": access.ErrRoleDeletedSyncPending.Error(), "warning_code": "role_deleted_sync_pending",
			})
			return
		}
		h.writeRoleError(c, "role_delete", err)
		return
	}
	c.Status(http.StatusNoContent)
}

// 页码、行号游标和快照均为正十进制整数，限制在有符号 BIGINT 范围内。
func auditPageValue(values []string) (uint64, error) {
	if len(values) != 1 {
		return 0, errors.New("分页参数缺失或重复")
	}
	value, err := strconv.ParseUint(values[0], 10, 63)
	if err != nil {
		// 保留解析失败原因，避免将不可信参数原文带入日志。
		if numberError, ok := errors.AsType[*strconv.NumError](err); ok {
			return 0, numberError.Err
		}
		return 0, err
	}
	if value == 0 || strconv.FormatUint(value, 10) != values[0] {
		return 0, errors.New("分页参数必须是规范的正整数")
	}
	return value, nil
}

func (h accessHandler) listAuditLogs(c *gin.Context) {
	query := c.Request.URL.Query()
	limit, _ := strconv.Atoi(query.Get("limit"))
	var before time.Time
	if value := query.Get("before"); value != "" {
		parsed, err := time.Parse(time.RFC3339Nano, value)
		if err != nil {
			h.logger.Warn("审计日志游标无效", "operation", "audit_list_cursor", "request_id", requestIDFrom(c), "err", errors.New("时间游标格式无效"))
			writeError(c, http.StatusBadRequest, "invalid_cursor", "审计日志分页游标无效")
			return
		}
		before = parsed
	}
	var page any
	var err error
	if query.Has("page") || query.Has("snapshot") {
		number, parseErr := auditPageValue(query["page"])
		var snapshot uint64
		if parseErr == nil && query.Has("snapshot") {
			snapshot, parseErr = auditPageValue(query["snapshot"])
		}
		if parseErr == nil && query.Has("cursor") {
			parseErr = errors.New("页码和行号游标不能同时使用")
		}
		if parseErr != nil {
			h.logger.Warn("审计日志分页参数无效", "operation", "audit_list_page", "request_id", requestIDFrom(c), "err", parseErr)
			writeError(c, http.StatusBadRequest, "invalid_page", "审计日志分页参数无效")
			return
		}
		page, err = h.audits.ListNumberedPage(c.Request.Context(), int64(number), limit, before, snapshot)
	} else {
		var cursor uint64
		if query.Has("cursor") {
			cursor, err = auditPageValue(query["cursor"])
			if err != nil {
				h.logger.Warn("审计日志行号游标无效", "operation", "audit_list_cursor", "request_id", requestIDFrom(c), "err", err)
				writeError(c, http.StatusBadRequest, "invalid_cursor", "审计日志分页游标无效")
				return
			}
		}
		page, err = h.audits.ListPage(c.Request.Context(), limit, before, cursor)
	}
	if err != nil {
		h.logger.Error("查询审计日志失败", "operation", "audit_list", "request_id", requestIDFrom(c), "limit", limit, "numbered", query.Has("page"), "err", err)
		writeInternalError(c)
		return
	}
	c.JSON(http.StatusOK, page)
}

func (h accessHandler) writeRoleError(c *gin.Context, operation string, err error) {
	h.logger.Warn("角色操作失败", "operation", operation, "request_id", requestIDFrom(c), "role_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, access.ErrInvalidRole):
		writeError(c, http.StatusBadRequest, "invalid_role", access.ErrInvalidRole.Error())
	case errors.Is(err, access.ErrInvalidPermission):
		writeError(c, http.StatusBadRequest, "invalid_permission", access.ErrInvalidPermission.Error())
	case errors.Is(err, access.ErrAccessDelegationDenied):
		writeError(c, http.StatusForbidden, "permission_delegation_denied", access.ErrAccessDelegationDenied.Error())
	case errors.Is(err, access.ErrRolePermissionsSyncDisabled):
		writeError(c, http.StatusConflict, "role_permissions_saved_members_disabled", access.ErrRolePermissionsSyncDisabled.Error())
	case errors.Is(err, access.ErrRolePermissionsSyncUnsafe):
		writeError(c, http.StatusInternalServerError, "role_permissions_saved_sync_unsafe", "角色权限已保存，但系统未能确认旧权限已失效，请立即联系系统管理员且不要重复提交")
	case errors.Is(err, access.ErrRoleNameExists):
		writeError(c, http.StatusConflict, "role_name_exists", access.ErrRoleNameExists.Error())
	case errors.Is(err, access.ErrRoleNotFound):
		writeError(c, http.StatusNotFound, "role_not_found", access.ErrRoleNotFound.Error())
	case errors.Is(err, access.ErrRoleInUse):
		writeError(c, http.StatusConflict, "role_in_use", access.ErrRoleInUse.Error())
	default:
		writeInternalError(c)
	}
}

func toRoleInput(request roleRequest) access.RoleInput {
	return access.RoleInput{
		Name: request.Name, DisplayName: request.DisplayName,
		Description: request.Description, Permissions: request.Permissions,
	}
}

func writeError(c *gin.Context, status int, code, message string) {
	c.JSON(status, errorResponse{Code: code, Message: message, RequestID: requestIDFrom(c)})
}

func writeInternalError(c *gin.Context) {
	writeError(c, http.StatusInternalServerError, "internal_error", "服务暂时不可用，请稍后重试")
}
