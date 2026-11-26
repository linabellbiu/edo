package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (h pipelineHandler) applicationOperationResources(c *gin.Context) {
	result, err := h.service.ListApplicationOperationResources(pipelineRequestContext(c), c.Param("id"))
	if err != nil {
		h.writeError(c, "application_operation_resources", err)
		return
	}
	c.JSON(http.StatusOK, result)
}
