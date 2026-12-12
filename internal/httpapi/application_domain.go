package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"edo/internal/applifetime"
	"edo/internal/database"
	dnsmanager "edo/internal/dns"
)

type applicationDomainHandler struct {
	dns       *dnsmanager.Service
	lifetimes *applifetime.Service
	logger    *slog.Logger
}

func (h applicationDomainHandler) fail(c *gin.Context, err error) {
	h.logger.WarnContext(c.Request.Context(), "处理应用域名或期限失败", "operation", c.Request.Method+" "+c.FullPath(), "resource_id", c.Param("id"), "request_id", requestIDFrom(c), "err", err)
	if errors.Is(err, dnsmanager.ErrCertificatePermission) {
		writeError(c, http.StatusForbidden, "certificate_permission", dnsmanager.ErrCertificatePermission.Error())
		return
	}
	if errors.Is(err, errRequestAuthorizationDenied) {
		writeError(c, http.StatusForbidden, "application_owner_required", "请在应用所属项目管理域名和期限")
		return
	}
	if errors.Is(err, dnsmanager.ErrWorkflowUnavailable) {
		writeError(c, http.StatusNotFound, "workflow_not_found", dnsmanager.ErrWorkflowUnavailable.Error())
		return
	}
	if errors.Is(err, dnsmanager.ErrVersion) || errors.Is(err, applifetime.ErrVersion) {
		writeError(c, http.StatusConflict, "application_domain_version", dnsmanager.RegistrationError(err))
		return
	}
	if msg := dnsmanager.RegistrationError(err); msg != "" {
		writeError(c, http.StatusConflict, "application_domain_conflict", msg)
		return
	}
	writeInternalError(c)
}
func (h applicationDomainHandler) bind(c *gin.Context, input any) bool {
	if err := c.ShouldBindJSON(input); err != nil {
		h.logger.WarnContext(c.Request.Context(), "应用域名或期限参数无效", "operation", c.FullPath(), "resource_id", c.Param("id"), "err", err)
		writeError(c, http.StatusBadRequest, "invalid_application_domain", "请检查域名或期限设置")
		return false
	}
	return true
}
func (h applicationDomainHandler) policy(c *gin.Context) {
	ctx, id := c.Request.Context(), c.Param("id")
	if c.Request.Method == http.MethodPut {
		var in dnsmanager.PolicyInput
		if !h.bind(c, &in) {
			return
		}
		in.Actor, _ = currentUser(c)
		if err := h.dns.SavePolicy(ctx, id, in); err != nil {
			h.fail(c, err)
			return
		}
		setAuditResourceID(c, id)
		c.Status(http.StatusNoContent)
		return
	}
	actor, _ := currentUser(c)
	view, err := h.dns.Policy(ctx, id, actor)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func domainRequestContext(c *gin.Context) context.Context {
	value, _ := assignedApplication(c)
	return value.DataContext(c.Request.Context())
}

func (h applicationDomainHandler) ownerOnly(c *gin.Context) {
	resource, assigned := assignedApplication(c)
	scope, scoped := database.DepartmentScopeFromContext(domainRequestContext(c))
	if assigned && !resource.Superuser || !scoped || scope.ProjectID == "" || resource.ApplicationID != c.Param("id") || scope.ProjectID != resource.OwnerProjectID {
		h.fail(c, errRequestAuthorizationDenied)
		c.Abort()
		return
	}
	c.Next()
}

func (h applicationDomainHandler) workspace(c *gin.Context) {
	ctx, id := domainRequestContext(c), c.Param("id")
	scope, _ := database.DepartmentScopeFromContext(ctx)
	terms, err := h.lifetimes.List(ctx, scope.ProjectID, []string{id})
	if err != nil {
		h.fail(c, err)
		return
	}
	term, ok := terms[id]
	if !ok {
		h.fail(c, applifetime.ErrNotFound)
		return
	}
	view, err := h.dns.Workspace(ctx, scope.ProjectID, id)
	if err != nil {
		h.fail(c, err)
		return
	}
	view.Lifetime = term
	view.Channels, err = h.lifetimes.Options(ctx, scope.ProjectID)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (h applicationDomainHandler) workflowDomains(c *gin.Context) {
	ctx, id := domainRequestContext(c), c.Param("id")
	scope, _ := database.DepartmentScopeFromContext(ctx)
	view, err := h.dns.WorkflowDomains(ctx, scope.ProjectID, id, c.Param("workflow_id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (h applicationDomainHandler) change(c *gin.Context) {
	var in struct {
		ID       string `json:"id" binding:"required,uuid"`
		TargetID string `json:"target_id" binding:"max=96"`
	}
	if !h.bind(c, &in) {
		return
	}
	ctx, id := domainRequestContext(c), c.Param("id")
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if err := h.dns.ChangeBinding(ctx, scope.ProjectID, id, in.ID, in.TargetID, c.Request.Method == http.MethodDelete); err != nil {
		h.fail(c, err)
		return
	}
	setAuditResourceID(c, id)
	c.Status(http.StatusAccepted)
}

func (h applicationDomainHandler) lifetime(c *gin.Context) {
	var in applifetime.Input
	if !h.bind(c, &in) {
		return
	}
	ctx, id := domainRequestContext(c), c.Param("id")
	scope, _ := database.DepartmentScopeFromContext(ctx)
	actor, _ := currentUser(c)
	term, err := h.lifetimes.Save(ctx, scope.ProjectID, id, actor.ID, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	setAuditResourceID(c, id)
	c.JSON(http.StatusOK, term)
}
