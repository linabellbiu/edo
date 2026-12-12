package httpapi

import (
	"errors"
	"net/http"

	"edo/internal/pipeline"
	"github.com/gin-gonic/gin"
)

func (h pipelineHandler) detectDeliveryProfile(c *gin.Context) {
	ctx := pipelineRequestContext(c)
	appID := c.Param("id")
	const operation = "delivery_profile"
	if value, ok := c.Get(applicationResourceAccessKey); ok {
		if resource, shared := value.(pipeline.ApplicationResourceAccess); shared {
			if err := h.validateSharedApplicationResourceInputs(c, map[string][]string{"repository": {resource.RepositoryID}}); err != nil {
				h.writeError(c, operation, err)
				return
			}
		}
	}
	// 只识别已关联代码仓库的默认分支。客户端不能指定仓库地址、文件路径或认证凭据。
	profile, err := h.service.DetectDeliveryProfile(ctx, appID, "")
	if err != nil {
		if errors.Is(err, pipeline.ErrComposeSource) {
			h.logger.WarnContext(ctx, "识别应用仓库失败", "operation", operation, "application_id", appID, "err", err)
			writeError(c, http.StatusBadRequest, "delivery_profile_unavailable", "无法识别仓库，请检查默认分支和读取权限，或手动选择模板")
			return
		}
		h.writeError(c, operation, err)
		return
	}
	c.JSON(http.StatusOK, profile)
}
