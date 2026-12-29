package httpapi

import (
	"net/http"

	"edo/internal/assistant"
	"github.com/gin-gonic/gin"
)

func (h assistantHandler) revealAPIKey(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	var input struct {
		ExpectedVersion uint64 `json:"expected_version" binding:"required"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		h.logger.Warn("查看助手密钥的版本参数无效", "operation", "assistant_key_bind", "request_id", requestIDFrom(c), "err", err)
		writeError(c, http.StatusBadRequest, "assistant_invalid", assistant.ErrInvalidInput.Error())
		return
	}
	user, _ := currentUser(c)
	key, err := h.service.RevealAPIKey(c.Request.Context(), user, input.ExpectedVersion)
	if err != nil {
		h.fail(c, "assistant_key_reveal", err)
		return
	}
	// 成功审计已经写入，拒绝及失败仍由审计中间件记录。
	c.Set(auditCommittedKey, true)
	c.JSON(http.StatusOK, gin.H{"api_key": key})
}
