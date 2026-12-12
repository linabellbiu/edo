package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/kube"
)

func registerIngressProxy(protected *gin.RouterGroup, deps Dependencies) {
	h := clusterHandler{kube: deps.Kubernetes, logger: deps.Logger}
	read := func(permission string) gin.HandlerFunc {
		return requirePermission(deps.Access, deps.Logger, permission)
	}
	previewPermissions := []string{"application.read", "pipeline_run.read", access.PermissionRepositoryRead, access.PermissionDeploymentRead, "kubernetes.workload.read"}
	// PR 检查需要同时具备每项权限。创建前再次核对会话及项目上下文。
	check := func(c *gin.Context, preview bool) error {
		user, ok := currentUser(c)
		if !ok {
			return errRequestAuthorizationDenied
		}
		codes := []string{"kubernetes.network.read"}
		if preview {
			codes = append(codes, previewPermissions...)
		}
		for _, code := range codes {
			allowed, err := requestPermission(c, deps.Access, user, code)
			if err != nil {
				return err
			}
			if !allowed {
				return errRequestAuthorizationDenied
			}
		}
		return nil
	}
	write := func(apply bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
			var input kube.IngressProxyInput
			if err := c.ShouldBindJSON(&input); err != nil {
				deps.Logger.WarnContext(c.Request.Context(), "域名代理参数解析失败", "operation", "ingress_proxy_bind", "request_id", requestIDFrom(c), "err", err)
				writeError(c, http.StatusBadRequest, "invalid_proxy", kube.ErrProxyTarget.Error())
				return
			}
			if err := check(c, input.Preview); err != nil {
				deps.Logger.WarnContext(c.Request.Context(), "核验代理来源权限失败", "operation", "ingress_proxy_check", "request_id", requestIDFrom(c), "err", err)
				writeError(c, http.StatusForbidden, "permission_denied", "没有查看代理来源的权限")
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
			defer cancel()
			authorize := requestAuthorization(deps, c, "kubernetes.network.create")
			recheck := func(ctx context.Context) error {
				if err := authorize(ctx); err != nil {
					return err
				}
				return check(c, input.Preview)
			}
			verify := func(_ context.Context, id, uid, image string) (*kube.PreviewSource, error) {
				result, err := deps.Pipelines.CheckIngressPreview(ctx, id, &input, uid, image)
				if err != nil {
					return nil, err
				}
				return &result.Source, nil
			}
			setAuditResourceID(c, input.Cluster+"/services/"+input.Namespace+"/"+input.Service)
			// 集群目录沿用平台操作者的部门。PR 归属验证和授权复核保留原来的项目上下文。
			actor, _ := currentUser(c)
			scope, _ := database.DepartmentScopeFromContext(ctx)
			scope.DepartmentID = actor.DepartmentID
			kubeCtx := database.WithDepartmentScope(ctx, scope)
			result, err := deps.Kubernetes.CreateIngressProxy(kubeCtx, input, apply, verify, recheck)
			if err != nil {
				for _, stable := range []error{kube.ErrProxyTarget, kube.ErrProxyChanged, kube.ErrProxyClass, kube.ErrProxyIssuer, kube.ErrProxyPreview} {
					if errors.Is(err, stable) {
						writeError(c, http.StatusBadRequest, "invalid_ingress_proxy", stable.Error())
						return
					}
				}
				h.resourceError(c, "ingress_proxy_create", err)
				return
			}
			setAuditResourceID(c, input.Cluster+"/ingresses/"+input.Namespace+"/"+result.Name)
			setAuditMetadata(c, map[string]any{"service_uid": input.UID, "ingress_uid": result.UID, "preview": input.Preview, "class": input.Class, "tls": input.IssuerKind != ""})
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, result)
		}
	}
	protected.POST("/deployments/ingress-proxies/validate", read("kubernetes.network.create"), write(false))
	protected.POST("/deployments/ingress-proxies", auditAction(deps.Audits, deps.Logger, "kubernetes.ingress.create", "kubernetes_ingress"), read("kubernetes.network.create"), write(true))
	protected.GET("/kubernetes/clusters/:id/ingresses/:name/certificate", read("kubernetes.network.read"), func(c *gin.Context) {
		state, err := deps.Kubernetes.IngressCertificateStatus(c.Request.Context(), c.Param("id"), c.Query("namespace"), c.Param("name"), c.Query("uid"))
		if err != nil {
			h.resourceError(c, "ingress_certificate", err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"state": state})
	})
	protected.GET("/deployments/ingress-proxies/preview/:deployment", func(c *gin.Context) {
		if err := check(c, true); err != nil {
			deps.Logger.WarnContext(c.Request.Context(), "检查 PR 状态权限失败", "operation", "preview_permission", "request_id", requestIDFrom(c), "err", err)
			writeError(c, http.StatusForbidden, "permission_denied", "没有核对 PR 预览的权限")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		defer cancel()
		result, err := deps.Pipelines.CheckIngressPreview(ctx, c.Param("deployment"), nil, "", "")
		if err != nil {
			writeError(c, http.StatusBadRequest, "preview_unavailable", "无法核对预览状态，请检查原发布和代码平台连接")
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, result)
	})
}
