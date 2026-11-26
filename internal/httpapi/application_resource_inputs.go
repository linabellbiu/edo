package httpapi

import (
	"edo/internal/pipeline"
	"github.com/gin-gonic/gin"
)

// 应用分配只开放该应用已关联的资源，不能借用原项目范围读取任意输入。
func (h pipelineHandler) validateSharedApplicationResourceInputs(c *gin.Context, references map[string][]string) error {
	value, _ := c.Get(applicationResourceAccessKey)
	resource, shared := value.(pipeline.ApplicationResourceAccess)
	applicationID := resource.ApplicationID
	if applicationID == "" {
		applicationID = c.Param("id")
	}
	if err := h.service.ValidateApplicationProjectResourceInputs(pipelineRequestContext(c), applicationID, references); err != nil {
		return err
	}
	if !shared || resource.AssignmentID == "" {
		return nil
	}
	allowed, err := h.service.AllowedApplicationResourceIDs(pipelineRequestContext(c), resource.ApplicationID)
	if err != nil {
		return err
	}
	for kind, ids := range references {
		for _, id := range ids {
			if id == "" || allowed[kind][id] {
				continue
			}
			h.logger.WarnContext(c.Request.Context(), "共享应用引用了未关联资源", "operation", "shared_application_resource_input",
				"application_id", resource.ApplicationID, "access_project_id", resource.AccessProjectID, "resource_kind", kind, "resource_id", id,
				"err", pipeline.ErrAssignedApplicationResource)
			return pipeline.ErrAssignedApplicationResource
		}
	}
	return nil
}
