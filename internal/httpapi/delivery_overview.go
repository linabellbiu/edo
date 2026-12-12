package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/deliverymetrics"
	"edo/internal/pipeline"
)

// 概览沿用各自资源的项目中间件、授权及数据范围，不通过首页权限代读。
func registerDeliveryOverview(protected *gin.RouterGroup, deps Dependencies) {
	read := func(permission string) gin.HandlerFunc {
		return requirePermission(deps.Access, deps.Logger, permission)
	}
	window := func(c *gin.Context) (deliverymetrics.Window, bool) {
		days, err := strconv.Atoi(c.DefaultQuery("days", "7"))
		if err != nil || days != 7 && days != 30 && days != 90 {
			deps.Logger.WarnContext(c.Request.Context(), "交付统计范围无效", "operation", "overview_range", "request_id", requestIDFrom(c), "err", pipeline.ErrInvalidRunQuery)
			writeError(c, http.StatusBadRequest, "invalid_overview_range", "请选择 7 天、30 天或 90 天")
			return deliverymetrics.Window{}, false
		}
		c.Header("Cache-Control", "no-store")
		return deliverymetrics.NewWindow(time.Now(), days), true
	}
	protected.GET("/pipeline-runs/overview", read("pipeline_run.read"), func(c *gin.Context) {
		w, ok := window(c)
		if !ok {
			return
		}
		result, err := deps.Pipelines.RunOverview(c.Request.Context(), w)
		if err != nil {
			pipelineHandler{logger: deps.Logger}.writeError(c, "run_overview", err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	protected.GET("/deployments/overview", read(access.PermissionDeploymentRead), func(c *gin.Context) {
		w, ok := window(c)
		if !ok {
			return
		}
		user, _ := currentUser(c)
		can := func(permission string) bool {
			allowed, err := requestPermission(c, deps.Access, user, permission)
			if err != nil {
				deps.Logger.WarnContext(c.Request.Context(), "发布概览关联信息授权核验失败", "operation", "overview_permission", "request_id", requestIDFrom(c), "permission", permission, "err", err)
			}
			return err == nil && allowed
		}
		result, err := deps.Deployments.DeliveryOverview(c.Request.Context(), w, can("application.read"), can(access.PermissionUserRead))
		if err != nil {
			writeInternalError(c)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	protected.GET("/deployments/overview/applications", read("application.read"), read(access.PermissionDeploymentRead), func(c *gin.Context) {
		result, err := deps.Deployments.ApplicationDeliveryStates(c.Request.Context())
		if err != nil {
			writeInternalError(c)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"states": result})
	})
	protected.GET("/docker/containers/overview", read(access.PermissionClusterRead), func(c *gin.Context) {
		result, err := deps.Docker.ContainerOverview(c.Request.Context())
		if err != nil {
			writeInternalError(c)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, result)
	})
}
