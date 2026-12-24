package pipeline

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"edo/internal/configfile"
	"edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/model"
)

// 关闭的任务也会保存来源引用。和启用任务共用一次批量读取，避免无效引用进入草稿。
func workflowDeploymentSources(stages []model.WorkflowStage) (ids []string, copies []model.WorkflowNode) {
	seen := make(map[string]bool)
	for _, stage := range stages {
		for _, node := range stage.Tasks {
			if node.Type != model.WorkflowNodeDeploy {
				continue
			}
			id := node.Config.DeploymentPlanID
			if node.Config.InlineDeploymentPlan != nil && (id != "" || node.Config.DeploymentSource == "plan") {
				copies = append(copies, node)
			} else if node.Disabled {
				continue
			}
			if id != "" && !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
	}
	return ids, copies
}

// 库方案只提供来源身份。配置与目标由任务独立保存，不能用快照绕过来源的项目或状态校验。
func validInlineDeploymentSource(ctx context.Context, application *model.Application, config model.WorkflowNodeConfig, plan model.DeploymentPlan) bool {
	if config.DeploymentSource != "plan" || config.DeploymentPlanID == "" || config.DeploymentPlanID != plan.ID || !config.InlineDeploymentPlan.MatchesLibrarySource(plan) {
		return false
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if application != nil && application.ProjectID != "" {
		return plan.ProjectID == application.ProjectID && plan.DepartmentID == application.DepartmentID
	}
	return plan.ProjectID == cmp.Or(scope.ProjectID, database.GlobalDefaultProjectID()) && plan.DepartmentID == cmp.Or(scope.DepartmentID, database.DefaultDepartmentID)
}

// 只接受目标的可配置字段，不保存客户端传入的资源身份和归属。
func normalizeInlineDeploymentTarget(input *model.WorkflowDeploymentPlan) {
	if t := input.DeploymentTarget; t != nil {
		input.DeploymentTarget = &model.DeploymentTarget{Platform: t.Platform, EnvironmentID: t.EnvironmentID, HostIDs: t.HostIDs, HostID: t.HostID, RuntimeID: t.RuntimeID,
			WorkingDirectory: t.WorkingDirectory, Namespace: t.Namespace, WorkloadName: t.WorkloadName, ContainerName: t.ContainerName, RolloutTimeout: input.TimeoutSeconds}
	}
}

func normalizeInlineDeploymentPlan(input *model.WorkflowDeploymentPlan, sources ...*model.WorkflowComposeSource) error {
	if len(sources) > 0 && sources[0] != nil {
		if input == nil || input.Kind != model.DeploymentPlanComposeStack || !validResourceName(input.Name) || input.DeploymentTarget == nil || input.TimeoutSeconds < 60 || input.TimeoutSeconds > 3600 {
			return ErrInvalidWorkflow
		}
		if err := normalizeDeploymentExecution(input.Kind, "", input.ExecutionConfig); err != nil {
			return err
		}
		input.Script = ""
		input.ComposeYAML = ""
		input.ServiceName = ""
		normalizeInlineDeploymentTarget(input)
		return nil
	}
	if input == nil {
		return nil
	}
	var target *deployment.TargetInput
	if t := input.DeploymentTarget; t != nil {
		target = &deployment.TargetInput{Name: input.Name, Description: input.Description, Platform: t.Platform, EnvironmentID: t.EnvironmentID,
			HostIDs: t.HostIDs, HostID: t.HostID, RuntimeID: t.RuntimeID, WorkingDirectory: t.WorkingDirectory, Namespace: t.Namespace, WorkloadName: t.WorkloadName, ContainerName: t.ContainerName, RolloutTimeout: input.TimeoutSeconds}
	}
	normalized, err := normalizeDeploymentPlanInput(DeploymentPlanInput{Name: input.Name, Kind: input.Kind, Description: input.Description,
		ExecutionConfig: input.ExecutionConfig, Script: input.Script, ComposeYAML: input.ComposeYAML, ServiceName: input.ServiceName, DockerConfig: input.DockerConfig, TimeoutSeconds: input.TimeoutSeconds, DeploymentTarget: target})
	if err != nil {
		if errors.Is(err, ErrDeploymentInputs) || errors.Is(err, configfile.ErrParameters) {
			return err
		}
		return fmt.Errorf("%w：自定义部署方案无效，请检查执行方式和参数", ErrInvalidWorkflow)
	}
	input.Name, input.Kind, input.Description = normalized.Name, normalized.Kind, normalized.Description
	input.Script, input.ComposeYAML, input.ServiceName = normalized.Script, normalized.ComposeYAML, normalized.ServiceName
	input.ExecutionConfig = normalized.ExecutionConfig
	input.DockerConfig, input.TimeoutSeconds = normalized.DockerConfig, normalized.TimeoutSeconds
	normalizeInlineDeploymentTarget(input)
	return nil
}

func workflowDeploymentPlanKey(node model.WorkflowNode) string {
	snapshot := node.Config.DeploymentOverride
	if node.Config.InlineDeploymentPlan != nil || model.HasWorkflowDeploymentChanges(snapshot) || snapshot != nil && snapshot.PlanSnapshot != nil && snapshot.PlanSnapshot.DeploymentTargetID == "" {
		id, _ := model.InlineDeploymentIdentity("", node.ID)
		return id
	}
	return node.Config.DeploymentPlanID
}

func (s *Service) resolveInlineDeploymentPlan(ctx context.Context, application *model.Application, workflowID string, node model.WorkflowNode, databases ...*gorm.DB) (*model.DeploymentPlan, *model.DeploymentTarget, error) {
	if s.deployments == nil {
		s.logger.ErrorContext(ctx, "自定义部署解析服务不可用", "operation", "workflow_inline_resolve", "node_id", node.ID, "err", ErrInvalidWorkflow)
		return nil, nil, ErrInvalidWorkflow
	}
	if err := s.validateDeploymentExecutionReferences(ctx, node.Config.InlineDeploymentPlan.ExecutionConfig, databases...); err != nil {
		return nil, nil, err
	}
	service := s.deployments
	if len(databases) > 0 {
		service = service.WithTransaction(databases[0])
	}
	plan, target, err := service.ResolveInlinePlan(ctx, node.Config.InlineDeploymentPlan, workflowID, node.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("%w：自定义部署方案的执行目标不可用", ErrInvalidWorkflow)
	}
	if !deploymentPlanSupportsTarget(plan.Kind, target.Platform) {
		s.logger.ErrorContext(ctx, "自定义部署方式与目标不匹配", "operation", "workflow_inline_resolve", "node_id", node.ID, "err", ErrDeploymentPlanTargetMismatch)
		return nil, nil, ErrDeploymentPlanTargetMismatch
	}
	if application != nil {
		plan.ProjectID, plan.DepartmentID = application.ProjectID, application.DepartmentID
		target.ProjectID, target.DepartmentID = application.ProjectID, application.DepartmentID
	}
	return plan, target, nil
}
