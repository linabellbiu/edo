package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/buildagent"
	"edo/internal/configuration"
	"edo/internal/database"
)

type buildAgentPage struct {
	offset, limit int
}

func parseAgentPage(key string) (buildAgentPage, bool) {
	pageText, sizeText, ok := strings.Cut(key, ":")
	page, pageErr := strconv.Atoi(pageText)
	size, sizeErr := strconv.Atoi(sizeText)
	if !ok || pageErr != nil || sizeErr != nil || page < 1 || page > 1_000_000 || size < 1 || size > 100 {
		return buildAgentPage{}, false
	}
	return buildAgentPage{offset: (page - 1) * size, limit: size}, true
}

func agentPage(c *gin.Context, deps Dependencies) (buildAgentPage, bool) {
	if !c.Request.URL.Query().Has("page") && !c.Request.URL.Query().Has("page_size") {
		// 非分页管理接口调用保持原有返回，长连接只接收有界页。
		return buildAgentPage{}, true
	}
	page, ok := parseAgentPage(c.DefaultQuery("page", "1") + ":" + c.DefaultQuery("page_size", "10"))
	if !ok {
		deps.Logger.Warn("构建机分页参数无效", "operation", "build_agent_page", "request_id", requestIDFrom(c))
		writeError(c, http.StatusBadRequest, "invalid_page", "请选择有效的页码和每页条数")
	}
	return page, ok
}

func registerBuildAgentRoutes(api, protected *gin.RouterGroup, deps Dependencies) {
	hub := deps.BuildAgents
	if hub == nil {
		return
	}
	api.POST("/build-agent/:action", func(c *gin.Context) {
		hub.ServeAgent(c.Writer, c.Request, c.ClientIP())
	})
	agents := protected.Group("/settings/build-agents")
	agents.GET("/ws", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), streamBuildAgents(deps))
	agents.GET("", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), func(c *gin.Context) {
		page, ok := agentPage(c, deps)
		if !ok {
			return
		}
		scope, _ := database.DepartmentScopeFromContext(c.Request.Context())
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, hub.ViewPage(scope.ProjectID, page.offset, page.limit))
	})
	register := func(method, path, action string) {
		agents.Handle(method, path,
			auditAction(deps.Audits, deps.Logger, "settings.build_agent."+action, "build_agent"),
			requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate),
			func(c *gin.Context) {
				page, ok := agentPage(c, deps)
				if !ok {
					return
				}
				ctx := c.Request.Context()
				scope, _ := database.DepartmentScopeFromContext(ctx)
				actor, _ := currentUser(c)
				var request struct {
					buildagent.Update
					LegacyImage json.RawMessage `json:"workspace_image"`
				}
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
				if err := c.ShouldBindJSON(&request); err != nil {
					deps.Logger.WarnContext(ctx, "构建机参数格式无效", "operation", "agent_"+action, "user_id", actor.ID, "err", err)
					writeError(c, http.StatusBadRequest, "invalid_agent", "请检查构建机参数")
					return
				}
				if len(request.LegacyImage) != 0 {
					deps.Logger.WarnContext(ctx, "构建机设置不再接受运行镜像", "operation", "agent_"+action, "user_id", actor.ID, "project_id", scope.ProjectID)
					writeError(c, http.StatusBadRequest, "invalid_agent", "请刷新页面后重试。运行镜像已移至自定义构建的高级配置。")
					return
				}
				issued, err := hub.Mutate(ctx, scope.ProjectID, actor.ID, action, c.Param("id"), request.Update)
				if err != nil {
					deps.Logger.WarnContext(ctx, "保存构建机设置失败", "operation", "agent_"+action, "user_id", actor.ID, "project_id", scope.ProjectID, "err", err)
					switch {
					case errors.Is(err, configuration.ErrVersionConflict):
						writeError(c, http.StatusConflict, "agent_version_conflict", "构建设置已变更，请刷新后重试")
					case errors.Is(err, buildagent.ErrNetwork), errors.Is(err, buildagent.ErrInvalid), errors.Is(err, buildagent.ErrBusy), errors.Is(err, buildagent.ErrMissing):
						writeError(c, http.StatusBadRequest, "invalid_agent", err.Error())
					default:
						writeInternalError(c)
					}
					return
				}
				c.Header("Cache-Control", "no-store")
				result := gin.H{"settings": hub.ViewPage(scope.ProjectID, page.offset, page.limit)}
				if issued != nil {
					result["token"] = issued.Token
					result["network"] = issued.Network
				}
				c.JSON(http.StatusOK, result)
			})
	}
	register(http.MethodPut, "", "settings")
	register(http.MethodPost, "", "add")
	register(http.MethodPut, "/:id", "edit")
	register(http.MethodDelete, "/:id", "remove")
}
