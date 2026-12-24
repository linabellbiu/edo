package httpapi

import "github.com/gin-gonic/gin"

func (h pipelineHandler) validateApplicationResourceInputs(c *gin.Context, references map[string][]string) error {
	applicationID := requestApplicationResource(c).ApplicationID
	if applicationID == "" {
		applicationID = c.Param("id")
	}
	return h.service.ValidateApplicationProjectResourceInputs(pipelineRequestContext(c), applicationID, references)
}
