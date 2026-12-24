package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"edo/internal/database"
	"edo/internal/pipeline"
)

const applicationResourceAccessKey = "application_resource_access"

// applicationProjectAccess 只解析明确应用或运行的入口，不改变鉴权、审计及通用目录的项目。
func applicationProjectAccess(deps Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Pipelines == nil {
			c.Next()
			return
		}
		path := c.FullPath()
		var resource pipeline.ApplicationResourceAccess
		var err error
		if strings.HasPrefix(path, "/api/v1/applications/:id") && !strings.HasSuffix(path, "/project-assignments") {
			resource, err = deps.Pipelines.ResolveApplicationResourceAccess(c.Request.Context(), c.Param("id"))
		} else if strings.HasPrefix(path, "/api/v1/pipeline-runs/:id") {
			resource, err = deps.Pipelines.ResolveRunResourceAccess(c.Request.Context(), c.Param("id"))
		} else if strings.HasPrefix(path, "/api/v1/artifacts/:id") {
			resource, err = deps.Pipelines.ResolveArtifactResourceAccess(c.Request.Context(), c.Param("id"))
		} else {
			c.Next()
			return
		}
		if err != nil {
			deps.Logger.WarnContext(c.Request.Context(), "检查当前项目应用访问失败", "operation", "application_project_resolve", "request_id", requestIDFrom(c), "path", path, "resource_id", c.Param("id"), "err", err)
			if errors.Is(err, pipeline.ErrApplicationNotFound) || errors.Is(err, pipeline.ErrPipelineRunNotFound) {
				writeError(c, http.StatusNotFound, "application_resource_not_found", "应用或运行记录不存在")
			} else {
				writeInternalError(c)
			}
			c.Abort()
			return
		}
		if resource.Superuser && !deps.Pipelines.CheckApplicationResourceAccess(c.Request.Context(), resource, "application.read") {
			deps.Logger.WarnContext(c.Request.Context(), "超级管理员应用访问已失效", "operation", "superuser_application_access", "request_id", requestIDFrom(c), "application_id", resource.ApplicationID, "access_project_id", resource.AccessProjectID, "err", errRequestAuthorizationDenied)
			writeError(c, http.StatusForbidden, "permission_denied", "没有执行此操作的权限")
			c.Abort()
			return
		}
		if resource.ApplicationID != "" {
			c.Set(applicationResourceAccessKey, resource)
			setAuditMetadata(c, map[string]any{"application_id": resource.ApplicationID, "owner_project_id": resource.OwnerProjectID, "access_project_id": resource.AccessProjectID})
		}
		c.Next()
	}
}

func requestApplicationResource(c *gin.Context) pipeline.ApplicationResourceAccess {
	value, _ := c.Get(applicationResourceAccessKey)
	resource, _ := value.(pipeline.ApplicationResourceAccess)
	return resource
}

func pipelineRequestContext(c *gin.Context) context.Context {
	resource, _ := c.Get(applicationResourceAccessKey)
	if resolved, ok := resource.(pipeline.ApplicationResourceAccess); ok {
		return database.WithoutProjectResourceVisibility(resolved.DataContext(c.Request.Context()))
	}
	return c.Request.Context()
}

func applicationRequestAuthorization(deps Dependencies, c *gin.Context, permission string) func(context.Context) error {
	check := requestAuthorization(deps, c, permission)
	value, _ := c.Get(applicationResourceAccessKey)
	resource, resolved := value.(pipeline.ApplicationResourceAccess)
	original := c.Request.Context()
	return func(ctx context.Context) error {
		if err := check(ctx); err != nil {
			return err
		}
		if resolved && !deps.Pipelines.CheckApplicationResourceAccess(original, resource, permission) {
			return errRequestAuthorizationDenied
		}
		return nil
	}
}
