package pipeline

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

var ErrKubernetesTemplatePermission = errors.New("修改 Kubernetes 模板的副本或资源配置需要工作负载修改权限，修改网络需要服务与网络修改权限")

type kubernetesPermissionDenied string

func (e kubernetesPermissionDenied) Error() string { return string(e) }
func (e kubernetesPermissionDenied) Unwrap() error { return ErrKubernetesTemplatePermission }

// 仅显示当前操作实际缺少的权限，权限读取失败时不推断成员的具体授权。
func kubernetesPermissionError(fresh *access.FreshProjectAuthorization, workload, network bool) error {
	if fresh == nil {
		return ErrKubernetesTemplatePermission
	}
	workload = workload && !fresh.Permissions["kubernetes.workload.update"]
	network = network && !fresh.Permissions["kubernetes.network.update"]
	switch {
	case workload && network:
		return kubernetesPermissionDenied("需要 Kubernetes 的「修改工作负载」和「修改服务与网络」权限")
	case workload:
		return kubernetesPermissionDenied("需要 Kubernetes 的「修改工作负载」权限")
	case network:
		return kubernetesPermissionDenied("需要 Kubernetes 的「修改服务与网络」权限")
	}
	return nil
}

func KubernetesTemplatePermissionMessage(err error) string {
	var denied kubernetesPermissionDenied
	if errors.As(err, &denied) {
		return denied.Error()
	}
	return ErrKubernetesTemplatePermission.Error()
}

func (s *Service) validateKubernetesTemplateConfiguration(ctx context.Context, db *gorm.DB, cfg *model.KubernetesDeploymentSettings) error {
	if cfg == nil {
		return nil
	}
	if err := model.ValidateKubernetesDeploymentSettings(cfg); err != nil {
		return err
	}
	return s.requireKubernetesTemplatePermissions(ctx, db, "kubernetes_template_config_authorization", true, !model.KubernetesDeploymentNetworkDefault(cfg))
}

func (s *Service) requireKubernetesTemplatePermissions(ctx context.Context, db *gorm.DB, operation string, workload, network bool) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID == "" || scope.ProjectID == "" {
		s.logger.WarnContext(ctx, "Kubernetes 模板修改缺少操作者范围", "operation", operation, "err", ErrKubernetesTemplatePermission)
		return ErrKubernetesTemplatePermission
	}
	fresh, err := workflowInfrastructurePermissions(db, ctx, scope.UserID)
	if err != nil {
		s.logger.WarnContext(ctx, "读取 Kubernetes 模板修改权限失败", "operation", operation, "project_id", scope.ProjectID, "user_id", scope.UserID, "err", err)
		return ErrKubernetesTemplatePermission
	}
	if denied := kubernetesPermissionError(fresh, workload, network); denied != nil {
		s.logger.WarnContext(ctx, "Kubernetes 模板修改权限不足", "operation", operation, "project_id", scope.ProjectID, "user_id", scope.UserID, "err", denied)
		return denied
	}
	return nil
}

// 项目准入与基础设施动作分别复核；项目成员资格不授予 Kubernetes 管理权限。
func workflowInfrastructurePermissions(db *gorm.DB, ctx context.Context, userID string) (*access.FreshProjectAuthorization, error) {
	project, err := access.FreshApplicationExecutionPermissions(db, ctx, userID, access.ApplicationExecutionAccessFromContext(ctx))
	if err != nil {
		return nil, err
	}
	platform, err := access.FreshPlatformPermissions(db, ctx, userID)
	if err != nil {
		return nil, err
	}
	if project.User.AuthVersion != platform.User.AuthVersion || project.User.DepartmentID != platform.User.DepartmentID || project.User.IsSuperuser != platform.User.IsSuperuser {
		return nil, access.ErrAccessDelegationDenied
	}
	return platform, nil
}

// 手动选版本时只提示启用的部署任务。沿用已有制品只跳过构建和脚本检查，
// 不跳过部署。这里不访问集群，也不替代执行时逐任务授权。
func (s *Service) manualKubernetesWarnings(ctx context.Context, workflow *model.ReleaseWorkflow) ([]string, bool) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID == "" {
		return nil, false
	}
	tasks := workflowTasks(enabledWorkflowStages(workflow.Stages))
	plans := make(map[string]model.DeploymentPlan)
	seen := make(map[string]bool)
	var ids []string
	for _, task := range tasks {
		config := task.Config
		if task.Type != model.WorkflowNodeDeploy || config.InlineDeploymentPlan != nil || config.DeploymentPlanID == "" || seen[config.DeploymentPlanID] {
			continue
		}
		seen[config.DeploymentPlanID] = true
		ids = append(ids, config.DeploymentPlanID)
	}
	// 批量核对方案仍然启用，参数优先使用选用时冻结的方案快照。
	if len(ids) > 0 {
		var rows []model.DeploymentPlan
		if err := s.db.WithContext(ctx).Select("uuid", "execution_config").Where("uuid IN ? AND is_active = ? AND kind = ?", ids, true, model.DeploymentPlanKubernetes).Find(&rows).Error; err != nil {
			s.logger.WarnContext(ctx, "读取手动执行部署方案失败", "operation", "manual_workflow_plan_permissions", "workflow_id", workflow.ID, "err", err)
			return []string{"暂时无法检查部署权限，执行时会重新检查。"}, false
		}
		for _, row := range rows {
			plans[row.ID] = row
		}
	}
	var warnings []string
	var fresh *access.FreshProjectAuthorization
	for _, task := range tasks {
		if task.Type != model.WorkflowNodeDeploy {
			continue
		}
		override := task.Config.DeploymentOverride
		var config *model.DeploymentExecutionConfig
		if inline := task.Config.InlineDeploymentPlan; inline != nil {
			if inline.Kind != model.DeploymentPlanKubernetes {
				continue
			}
			config = inline.ExecutionConfig
		} else if base, ok := plans[task.Config.DeploymentPlanID]; ok {
			config = model.WorkflowDeploymentSnapshotBase(base, override).ExecutionConfig
		} else {
			continue
		}
		var settings *model.KubernetesDeploymentSettings
		if config != nil {
			settings = config.Kubernetes
		}
		network := false
		if override != nil && len(override.Kubernetes) > 0 {
			effective, err := model.ApplyWorkflowKubernetesPatch(settings, override.Kubernetes)
			if err != nil {
				s.logger.WarnContext(ctx, "手动执行部署配置无效", "operation", "manual_workflow_template_patch", "workflow_id", workflow.ID, "node_id", task.ID, "err", err)
				continue
			}
			settings = effective
			network, err = deploymentPatchChangesNetwork(override.Kubernetes)
			if err != nil {
				s.logger.WarnContext(ctx, "读取部署网络覆盖失败", "operation", "manual_workflow_template_network", "workflow_id", workflow.ID, "node_id", task.ID, "err", err)
				continue
			}
		}
		if settings == nil {
			continue
		}
		if fresh == nil {
			var err error
			fresh, err = workflowInfrastructurePermissions(s.db, ctx, scope.UserID)
			if err != nil {
				s.logger.WarnContext(ctx, "读取手动执行部署权限失败", "operation", "manual_workflow_template_permissions", "workflow_id", workflow.ID, "user_id", scope.UserID, "err", err)
				return []string{"暂时无法检查部署权限，执行时会重新检查。"}, false
			}
		}
		if denied := kubernetesPermissionError(fresh, true, network || !model.KubernetesDeploymentNetworkDefault(settings)); denied != nil {
			warnings = append(warnings, fmt.Sprintf("部署任务“%s”%s。", task.Name, denied))
		}
	}
	return warnings, len(warnings) > 0
}

func checkDuplicateKubernetesTargets(stages []model.WorkflowStage, plans map[string]model.DeploymentPlan, targets map[string]model.DeploymentTarget) []WorkflowIssue {
	seen := map[string]WorkflowIssue{}
	reported := map[string]bool{}
	issues := []WorkflowIssue{}
	for _, stage := range stages {
		for _, node := range stage.Tasks {
			if node.Type != model.WorkflowNodeDeploy {
				continue
			}
			plan, ok := plans[workflowDeploymentPlanKey(node)]
			if !ok {
				continue
			}
			t, ok := targets[plan.DeploymentTargetID]
			if !ok || t.Platform != model.DeploymentKubernetes {
				continue
			}
			key := t.RuntimeID + "/" + t.Namespace + "/" + t.WorkloadName
			if previous, exists := seen[key]; exists {
				if !reported[previous.NodeID] {
					issues = append(issues, previous)
					reported[previous.NodeID] = true
				}
				issues = append(issues, WorkflowIssue{Code: "duplicate_kubernetes_target", Message: "流水线存在重复的 Kubernetes 集群、命名空间和 Deployment 目标，不能执行", NodeID: node.ID, StageID: stage.ID})
				reported[node.ID] = true
			}
			seen[key] = WorkflowIssue{Code: "duplicate_kubernetes_target", Message: "流水线存在重复的 Kubernetes 集群、命名空间和 Deployment 目标，不能执行", NodeID: node.ID, StageID: stage.ID}
		}
	}
	return issues
}
