package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/projectresource"
)

const projectResourceAssociationKey = "project_resource_association"

type projectResourceAssociationProof struct {
	ProjectID string
	Kind      string
	ID        string
}

type projectResourceRoute struct {
	path, kind string
}

// 固定路由只覆盖独立根资源；应用及运行等派生资源使用各自的准确授权上下文。
var projectResourceRoutes = []projectResourceRoute{
	{"/repositories", "repository"},
	{"/workflow-templates", "workflow_template"},
	{"/build-plans", "build_plan"},
	{"/image-registries", "image_registry"},
	{"/deployment-plans", "deployment_plan"},
	{"/release-plans", "release_plan"},
	{"/delivery-variables", "delivery_variable"},
	{"/application-databases", "application_database"},
	{"/environments", "environment"},
	{"/hosts", "host"},
	{"/kubernetes/clusters", "cluster"},
	{"/docker/endpoints", "docker_endpoint"},
	{"/notification-channels", "notification_channel"},
	{"/dns/accounts", "dns_provider_account"},
	{"/dns/domains", "dns_domain"},
}

func projectResourceTable(kind string) string {
	for table, resourceKind := range projectresource.VisibilityTables() {
		if resourceKind == kind {
			return table
		}
	}
	return ""
}

func projectResourceBusinessRequest(path, method string) bool {
	path = strings.TrimPrefix(path, "/api/v1")
	// 聚合展示已有准确应用过滤；详情及写入须在解析真实应用证明后才能清除标记。
	if method == http.MethodGet && (path == "/applications" || path == "/pipeline-runs" || path == "/pipeline-runs/latest-by-workflow") {
		return false
	}
	for _, prefix := range []string{"/projects", "/project-resource-transfers", "/auth", "/users", "/roles", "/permissions", "/settings", "/organization", "/departments"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return false
		}
	}
	return true
}

func projectResourceRouteFor(path string) (projectResourceRoute, string, bool) {
	path = strings.TrimPrefix(path, "/api/v1")
	for _, resource := range projectResourceRoutes {
		if path == resource.path || resource.kind == "host" && (path == resource.path+"/statuses" || path == resource.path+"/bandwidth") ||
			resource.kind == "cluster" && path == resource.path+"/connection-statuses" {
			return resource, "", true
		}
		if path == resource.path+"/:id" || strings.HasPrefix(path, resource.path+"/:id/") {
			return resource, "id", true
		}
	}
	for _, terminal := range []struct{ path, parameter, kind string }{
		{"/terminals/hosts/:host_id/", "host_id", "host"},
		{"/terminals/docker/:endpoint_id/", "endpoint_id", "docker_endpoint"},
		{"/terminals/kubernetes/:cluster_id/", "cluster_id", "cluster"},
	} {
		if strings.HasPrefix(path, terminal.path) {
			return projectResourceRoute{kind: terminal.kind}, terminal.parameter, true
		}
	}
	return projectResourceRoute{}, "", false
}

func projectResourceAccess(deps Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if abortCanceledAuthorization(c) {
			return
		}
		if deps.ProjectResources == nil {
			c.Next()
			return
		}
		scope, scoped := database.DepartmentScopeFromContext(c.Request.Context())
		if !scoped || scope.ProjectID == "" {
			c.Next()
			return
		}
		user, _ := currentUser(c)
		if user != nil && !user.IsSuperuser && projectResourceBusinessRequest(c.FullPath(), c.Request.Method) {
			ctx := database.WithProjectResourceVisibility(c.Request.Context(), database.ProjectResourceVisibility{ProjectID: scope.ProjectID, Tables: projectresource.VisibilityTables()})
			c.Request = c.Request.WithContext(ctx)
		}
		resource, parameter, matched := projectResourceRouteFor(c.FullPath())
		if !matched {
			c.Next()
			return
		}
		if parameter == "" {
			if c.Request.Method == http.MethodGet {
				ctx := database.WithProjectResourceVisibility(c.Request.Context(), database.ProjectResourceVisibility{ProjectID: scope.ProjectID, Kind: resource.kind, Table: projectResourceTable(resource.kind)})
				c.Request = c.Request.WithContext(ctx)
			}
			c.Next()
			return
		}
		proof := projectResourceAssociationProof{ProjectID: scope.ProjectID, Kind: resource.kind, ID: c.Param(parameter)}
		c.Set(projectResourceAssociationKey, proof)
		if err := currentProjectResourceAssociation(c.Request.Context(), deps, user, proof); err != nil {
			if abortCanceledAuthorization(c) {
				return
			}
			deps.Logger.WarnContext(c.Request.Context(), "项目资源关联访问被拒绝", "operation", "project_resource_access", "request_id", requestIDFrom(c), "project_id", proof.ProjectID, "resource_kind", proof.Kind, "resource_id", proof.ID, "err", err)
			if err == errRequestAuthorizationDenied {
				writeError(c, http.StatusNotFound, "project_resource_not_found", "资源不存在或未关联到当前项目")
			} else {
				writeInternalError(c)
			}
			c.Abort()
			return
		}
		c.Next()
	}
}

func projectResourceAssociation(c *gin.Context) (projectResourceAssociationProof, bool) {
	value, exists := c.Get(projectResourceAssociationKey)
	proof, valid := value.(projectResourceAssociationProof)
	return proof, exists && valid
}

// user 必须是当前请求或持续鉴权重新从数据库读取的有效身份，不能复用旧会话里的超管字段。
func currentProjectResourceAssociation(ctx context.Context, deps Dependencies, user *model.User, proof projectResourceAssociationProof) error {
	if deps.ProjectResources == nil {
		return nil
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if user == nil || !user.IsActive || user.ID != scope.UserID || proof.ProjectID == "" || scope.ProjectID != proof.ProjectID || proof.Kind == "" || proof.ID == "" {
		return errRequestAuthorizationDenied
	}
	if user.IsSuperuser {
		return nil
	}
	associated, err := deps.ProjectResources.IsAssociated(ctx, proof.ProjectID, proof.Kind, proof.ID)
	if err != nil {
		return err
	}
	if !associated {
		return errRequestAuthorizationDenied
	}
	return nil
}
