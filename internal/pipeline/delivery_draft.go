package pipeline

import (
	"context"
	"slices"

	"edo/internal/model"
)

// 创建和停用在一次写入中完成，避免继承模板的自动触发器后抢先发布。
func (s *Service) configureDeliveryDraft(ctx context.Context, appID string, workflow *model.ReleaseWorkflow, input WorkflowCreateInput) error {
	if input.ExpectedTemplateRevision > 0 && (input.WorkflowTemplateID == "" || input.ExpectedTemplateRevision != workflow.WorkflowTemplateRevision) {
		return s.workflowMutationError(ctx, "delivery_draft_revision", appID, workflow.ID, ErrWorkflowRevisionConflict)
	}
	if input.Draft {
		workflow.IsActive = false
	}
	if input.ComposePath == "" {
		return nil
	}
	if input.Draft && input.PresetKey == "docker-compose" && slices.Contains(composeRootFileNames[:], input.ComposePath) {
		for i := range workflow.Stages {
			for j := range workflow.Stages[i].Tasks {
				task := &workflow.Stages[i].Tasks[j]
				if task.Type == model.WorkflowNodeDeploy && task.Config.ComposeSource != nil && task.Config.ComposeSource.Kind == "repository" {
					task.Config.ComposeSource.Path = input.ComposePath
					return nil
				}
			}
		}
	}
	return s.workflowMutationError(ctx, "delivery_draft_compose_source", appID, workflow.ID, ErrComposeSource)
}
