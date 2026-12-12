package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/audit"
)

func (h projectHandler) authorization(c *gin.Context) {
	actor, _ := currentUser(c)
	result, err := h.service.ProjectAuthorization(c.Request.Context(), actor, c.Param("id"))
	if err != nil {
		h.fail(c, "project_authorization_read", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h projectHandler) saveAuthorization(c *gin.Context) {
	var input access.ProjectAuthorizationInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.logger.WarnContext(c.Request.Context(), "项目授权参数无效", "operation", "project_authorization_bind", "project_id", c.Param("id"), "err", err)
		h.fail(c, "project_authorization_bind", access.ErrProjectAuthorizationInvalid)
		return
	}
	actor, _ := currentUser(c)
	input.Audit = audit.RecordInput{RequestID: requestIDFrom(c), ClientIP: c.ClientIP(), UserAgent: truncateText(c.Request.UserAgent(), 512)}
	result, err := h.service.SetProjectAuthorization(c.Request.Context(), actor, c.Param("id"), input)
	// 策略同步发生在成功审计及授权一起提交之后；同步延迟也不能重复记为失败操作。
	if err == nil || errors.Is(err, access.ErrProjectAuthorizationSync) {
		c.Set(auditCommittedKey, true)
	}
	if err != nil {
		h.fail(c, "project_authorization_save", err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h projectHandler) diagnosePermission(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	actor, _ := currentUser(c)
	result, err := h.service.DiagnoseProjectPermission(c.Request.Context(), actor, c.Param("id"), c.Query("user_id"), c.Query("permission"))
	if err != nil {
		h.fail(c, "project_permission_diagnosis", err)
		return
	}
	c.JSON(http.StatusOK, result)
}
