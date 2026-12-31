package httpapi

import (
	"edo/internal/access"
	"edo/internal/database"
	"errors"
	"github.com/gin-gonic/gin"
	"log/slog"
	"net/http"
	"strings"
)

type projectHandler struct {
	service *access.Service
	logger  *slog.Logger
}
type projectRequest struct {
	Name         string `json:"name" binding:"required,max=96"`
	Description  string `json:"description" binding:"max=255"`
	DepartmentID string `json:"department_id"`
	IsActive     bool   `json:"is_active"`
}

func projectScope(service *access.Service, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if abortCanceledAuthorization(c) {
			return
		}
		if service == nil {
			return
		}
		// 带宽按平台授权，切换当前项目不影响带宽及其成员。只匹配已注册的带宽路由。
		switch strings.TrimPrefix(c.FullPath(), "/api/v1") {
		case "/hosts/bandwidth", "/hosts/bandwidth/pools", "/hosts/bandwidth/pools/:id",
			"/hosts/bandwidth/pools/:id/members", "/hosts/:id/bandwidth", "/hosts/:id/bandwidth/network":
			return
		}
		path := strings.TrimPrefix(c.Request.URL.Path, "/api/v1")
		id := c.GetHeader("X-EDO-Project-ID")
		if id == "" {
			id = c.Query("project_id")
		}
		// 集群接入和连接测试使用相同的来源范围。显式指定项目时不能回退到默认部门。
		sharedCreate := id != "" && c.Request.Method == http.MethodPost && (path == "/monitor-rules" ||
			path == "/dns/accounts" || path == "/dns/domains" || path == "/kubernetes/clusters" || path == "/kubernetes/clusters/test")
		// DNS 目录保持部门可见，自动注册策略与证书配置按当前项目分别管理。
		dnsPath := strings.TrimPrefix(c.FullPath(), "/api/v1/dns/domains/:id/")
		registration := dnsPath == "registration" || dnsPath == "certificates" || strings.HasPrefix(dnsPath, "certificates/")
		domainList := path == "/dns/domains" && c.Request.Method == http.MethodGet && id != ""
		business := registration || domainList || sharedCreate || path == "/sql-changes" || strings.HasPrefix(path, "/sql-changes/") || path == "/delivery-variables" || strings.HasPrefix(path, "/delivery-variables/") || path == "/application-databases" || strings.HasPrefix(path, "/application-databases/") || path == "/environment-policies" || strings.HasPrefix(path, "/environment-policies/")
		business = business || path == "/project-resource-transfers" || strings.HasPrefix(path, "/project-resource-transfers/") || path == "/hosts/workflows"
		// 项目目录和关联操作使用当前项目；项目列表、授权等管理入口仍保留平台上下文。
		switch strings.TrimPrefix(c.FullPath(), "/api/v1") {
		case projectResourcesPath, projectResourceAssociationPath:
			business = true
		}
		for _, prefix := range []string{"/settings/build-agents", "/delivery-defaults", "/git-credentials", "/repositories", "/applications", "/workflows", "/workflow-templates", "/workflow-presets", "/workflow-runtime-versions", "/build-plans", "/image-registries", "/deployment-plans", "/release-plans", "/pipeline-runs", "/artifacts", "/deployments", "/notification-channels", "/notifications", "/schedules", "/tasks", "/events", "/assistant"} {
			if path == prefix || strings.HasPrefix(path, prefix+"/") {
				business = true
				break
			}
		}
		if (path == "/auth/me" || path == "/settings/builtin-variables" || path == "/roles" || strings.HasPrefix(path, "/roles/") || path == "/users" || strings.HasPrefix(path, "/users/") || path == "/permissions" || path == "/hosts" || strings.HasPrefix(path, "/hosts/") || path == "/environments" || strings.HasPrefix(path, "/environments/")) && id != "" {
			business = true
		}
		platformContext := path == "/roles" || strings.HasPrefix(path, "/roles/") || path == "/users" || strings.HasPrefix(path, "/users/") || path == "/permissions" || path == "/settings/builtin-variables" || path == "/hosts" || strings.HasPrefix(path, "/hosts/") || path == "/environments" || strings.HasPrefix(path, "/environments/")
		if path == "/hosts/workflows" {
			platformContext = false
		}
		if !business {
			return
		}
		user, ok := currentUser(c)
		if !ok {
			return
		}
		if id == "" {
			markProjectScopeRejection(c, "", "project_required")
			logger.Warn("业务请求缺少项目范围", "operation", "project_scope", "user_id", user.ID)
			writeError(c, 400, "project_required", "请先选择项目空间")
			c.Abort()
			return
		}
		project, err := service.ResolveProject(c.Request.Context(), user, id)
		if abortCanceledAuthorization(c) {
			return
		}
		if err != nil && !errors.Is(err, access.ErrProjectNotFound) {
			logger.Error("读取请求项目范围失败", "operation", "project_scope_lookup", "request_id", requestIDFrom(c), "user_id", user.ID, "project_id", projectAuditUUID(id), "err", err)
			writeInternalError(c)
			c.Abort()
			return
		}
		if err != nil || !project.IsActive || sharedCreate && !project.IsDefault && !user.IsSuperuser && project.DepartmentID != user.DepartmentID {
			if platformContext {
				logger.Debug("平台操作不采用不可访问的项目上下文", "operation", "platform_scope", "project_id", projectAuditUUID(id), "err", err)
				return
			}
			markProjectScopeRejection(c, id, "project_denied")
			logger.Warn("项目访问被拒绝", "operation", "project_scope", "user_id", user.ID, "project_id", projectAuditUUID(id), "err", err)
			writeError(c, http.StatusForbidden, "project_denied", "项目不可用或没有访问权限")
			c.Abort()
			return
		}
		departmentID := project.DepartmentID
		// 平台管理接口仅借用当前选中项目做上下文，不把非超管的部门范围切换到跨部门项目所属部门。
		if (platformContext || project.IsDefault) && !user.IsSuperuser {
			departmentID = user.DepartmentID
		}
		scope := database.DepartmentScope{UserID: user.ID, DepartmentID: departmentID, ProjectID: project.ID, AllDepartments: user.IsSuperuser}
		c.Request = c.Request.WithContext(database.WithDepartmentScope(c.Request.Context(), scope))
	}
}

func (h projectHandler) fail(c *gin.Context, operation string, err error) {
	h.logger.Warn("项目或组织操作失败", "operation", operation, "project_id", c.Param("id"), "err", err)
	switch {
	case errors.Is(err, access.ErrProjectAuthorizationSync), errors.Is(err, access.ErrProjectAuthorizationUnavailable):
		writeError(c, 503, "project_authorization_unavailable", err.Error())
	case errors.Is(err, access.ErrProjectNotFound):
		writeError(c, 404, "project_not_found", access.ErrProjectNotFound.Error())
	case errors.Is(err, access.ErrProjectDepartmentSelf), errors.Is(err, access.ErrAccessDelegationDenied), errors.Is(err, access.ErrSelfAccessUpdate):
		writeError(c, 403, "permission_denied", err.Error())
	case errors.Is(err, access.ErrProjectDepartment), errors.Is(err, access.ErrProjectInvalid), errors.Is(err, access.ErrProjectMember), errors.Is(err, access.ErrProjectDefaultMembership):
		writeError(c, 400, "invalid_project", err.Error())
	case errors.Is(err, access.ErrProjectAuthorizationConflict), errors.Is(err, access.ErrProjectConflict), errors.Is(err, access.ErrProjectInUse), errors.Is(err, access.ErrProjectDefault), errors.Is(err, access.ErrProjectLastOwner):
		writeError(c, 409, "project_conflict", err.Error())
	default:
		writeInternalError(c)
	}
}
func (h projectHandler) list(c *gin.Context) {
	user, _ := currentUser(c)
	if c.Query("scope") == "assignable" {
		// 供“用户访问配置”选择可绑定的项目；列出所有已启用项目（不限所属部门），不要求调用者是成员。
		if !user.IsSuperuser {
			allowed, err := h.service.HasPermission(c.Request.Context(), user, access.PermissionUserUpdate)
			if err != nil {
				h.fail(c, "project_assignable_permission", err)
				return
			}
			if !allowed {
				writeError(c, http.StatusForbidden, "access_denied", "没有配置用户访问的权限")
				return
			}
		}
		items, err := h.service.AssignableProjects(c.Request.Context(), user)
		if err != nil {
			h.fail(c, "project_assignable", err)
			return
		}
		c.JSON(200, gin.H{"projects": items})
		return
	}
	if c.Query("scope") == "manage" {
		items, err := h.service.ManageableProjects(c.Request.Context(), user)
		if abortCanceledAuthorization(c) {
			return
		}
		if err != nil {
			h.fail(c, "project_manage_list", err)
			return
		}
		c.JSON(200, gin.H{"projects": items})
		return
	}
	items, err := h.service.Projects(c.Request.Context(), user)
	if abortCanceledAuthorization(c) {
		return
	}
	if err != nil {
		h.fail(c, "project_list", err)
		return
	}
	c.JSON(200, gin.H{"projects": items})
}
func (h projectHandler) create(c *gin.Context) {
	var request projectRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("项目创建参数无效", "operation", "project_create_bind", "err", err)
		h.fail(c, "project_create_bind", access.ErrProjectInvalid)
		return
	}
	user, _ := currentUser(c)
	item, err := h.service.CreateProject(c.Request.Context(), user, request.Name, request.Description, request.DepartmentID)
	if err != nil {
		h.fail(c, "project_create", err)
		return
	}
	setAuditResourceID(c, item.ID)
	c.JSON(201, gin.H{"project": item})
}
func (h projectHandler) update(c *gin.Context) {
	var request projectRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.logger.Warn("项目修改参数无效", "operation", "project_update_bind", "err", err)
		h.fail(c, "project_update_bind", access.ErrProjectInvalid)
		return
	}
	user, _ := currentUser(c)
	if err := h.service.UpdateProject(c.Request.Context(), user, c.Param("id"), request.Name, request.Description, request.IsActive); err != nil {
		h.fail(c, "project_update", err)
		return
	}
	c.Status(204)
}
func (h projectHandler) remove(c *gin.Context) {
	user, _ := currentUser(c)
	if err := h.service.DeleteProject(c.Request.Context(), user, c.Param("id")); err != nil {
		h.fail(c, "project_delete", err)
		return
	}
	c.Status(204)
}
func (h projectHandler) detail(c *gin.Context) {
	user, _ := currentUser(c)
	item, err := h.service.ProjectAccess(c.Request.Context(), user, c.Param("id"))
	if err != nil {
		h.fail(c, "project_detail", err)
		return
	}
	c.JSON(200, item)
}

// 项目成员只表达访问范围，不再接收角色；角色在“组织与部门 → 配置权限”中绑定给用户。
func (h projectHandler) addMember(c *gin.Context) {
	user, _ := currentUser(c)
	if err := h.service.AddProjectMember(c.Request.Context(), user, c.Param("id"), c.Param("user_id")); err != nil {
		h.fail(c, "project_member_add", err)
		return
	}
	c.Status(204)
}
func (h projectHandler) removeMember(c *gin.Context) {
	user, _ := currentUser(c)
	if err := h.service.RemoveProjectMember(c.Request.Context(), user, c.Param("id"), c.Param("user_id")); err != nil {
		h.fail(c, "project_member_remove", err)
		return
	}
	c.Status(204)
}
func (h projectHandler) organization(c *gin.Context) {
	item, err := h.service.Organization(c.Request.Context())
	if err != nil {
		h.fail(c, "organization_read", err)
		return
	}
	c.JSON(200, gin.H{"organization": item})
}
func (h projectHandler) saveOrganization(c *gin.Context) {
	var request projectRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		h.fail(c, "organization_bind", access.ErrProjectInvalid)
		return
	}
	if err := h.service.UpdateOrganization(c.Request.Context(), request.Name, request.Description); err != nil {
		h.fail(c, "organization_update", err)
		return
	}
	c.Status(204)
}

func (h projectHandler) changeDepartment(c *gin.Context) {
	actor, _ := currentUser(c)
	if err := h.service.SetProjectDepartment(c.Request.Context(), actor, c.Param("id"), c.Param("department_id"), c.Request.Method == http.MethodPut); err != nil {
		h.fail(c, "project_department_update", err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h projectHandler) departmentProjects(c *gin.Context) {
	actor, _ := currentUser(c)
	items, err := h.service.DepartmentProjects(c.Request.Context(), actor, c.Param("id"))
	if err != nil {
		h.fail(c, "department_projects", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"projects": items})
}

func (h projectHandler) saveDepartmentProjects(c *gin.Context) {
	var input struct {
		Previous *[]string `json:"previous_project_ids" binding:"required,max=1000,dive,required,max=36"`
		Wanted   *[]string `json:"project_ids" binding:"required,max=1000,dive,required,max=36"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		h.logger.Warn("部门项目参数无效", "operation", "department_projects_bind", "department_id", c.Param("id"), "err", err)
		h.fail(c, "department_projects_bind", access.ErrProjectDepartment)
		return
	}
	actor, _ := currentUser(c)
	if err := h.service.SetDepartmentProjects(c.Request.Context(), actor, c.Param("id"), *input.Previous, *input.Wanted); err != nil {
		h.fail(c, "department_projects_update", err)
		return
	}
	c.Status(http.StatusNoContent)
}
