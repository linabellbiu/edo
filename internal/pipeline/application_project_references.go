package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/deployment"
	"edo/internal/model"
)

var (
	ErrApplicationProjectResourceRemoved     = errors.New("资源已从当前项目移除，请先恢复关联后再使用")
	ErrApplicationProjectResourceUnavailable = errors.New("项目资源关联暂时无法校验，请稍后重试")
)

// ValidateApplicationProjectResourceInputs 保留应用已有资源引用，但不能借应用入口新增已移除的项目资源。
func (s *Service) ValidateApplicationProjectResourceInputs(ctx context.Context, appID string, references map[string][]string) (err error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if scope.ProjectID == "" {
		return nil
	}
	ctx = database.WithoutProjectResourceVisibility(ctx)
	defer func() {
		if err != nil {
			logger := s.logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.WarnContext(ctx, "校验应用新增项目资源引用失败", "operation", "application_project_resource_inputs", "application_id", appID, "project_id", scope.ProjectID, "user_id", scope.UserID, "err", err)
			if !errors.Is(err, ErrApplicationProjectResourceRemoved) && !errors.Is(err, access.ErrAccessDelegationDenied) {
				err = ErrApplicationProjectResourceUnavailable
			}
		}
	}()
	query := s.db.WithContext(ctx).Model(&model.ProjectResourceExclusion{}).Where("project_id = ? AND is_removed = ?", scope.ProjectID, true)
	clauses := s.db.Session(&gorm.Session{NewDB: true})
	conditions := clauses.Where("1 = 0")
	selected := false
	for kind, ids := range references {
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == "" })
		if len(ids) > 0 {
			conditions = conditions.Or("resource_kind = ? AND resource_id IN ?", kind, ids)
			selected = true
		}
	}
	if !selected {
		return nil
	}
	var removed []model.ProjectResourceExclusion
	if err = query.Where(conditions).Select("resource_kind", "resource_id").Find(&removed).Error; err != nil {
		return err
	}
	if len(removed) == 0 {
		return nil
	}
	if err = authorizeApplicationSuperuser(ctx, s.db, appID, "application.read"); err != nil {
		return err
	}
	authorization, err := access.FreshApplicationExecutionPermissions(s.db, ctx, scope.UserID, access.ApplicationExecutionAccessFromContext(ctx))
	if err != nil {
		return err
	}
	if authorization.User.IsSuperuser {
		return nil
	}
	// 新建应用没有既有引用可继承；命中已移除资源时必须先恢复关联。
	if appID == "" {
		return ErrApplicationProjectResourceRemoved
	}
	snapshot, err := s.applicationResourceSnapshot(ctx, appID, authorization.User.DepartmentID)
	if err != nil {
		return err
	}
	// 公共流水线关联保存在实际应用流水线中，不从应用名称或客户端标识推断。
	if slices.ContainsFunc(removed, func(item model.ProjectResourceExclusion) bool { return item.ResourceKind == "workflow_template" }) {
		var workflows []model.ReleaseWorkflow
		if err = s.db.WithContext(ctx).Select("workflow_template_id").Where("application_id = ?", appID).Find(&workflows).Error; err != nil {
			return err
		}
		for _, workflow := range workflows {
			snapshot.allowed.add("workflow_template", workflow.WorkflowTemplateID)
		}
	}
	for _, resource := range removed {
		if !snapshot.allowed[resource.ResourceKind][resource.ResourceID] {
			return ErrApplicationProjectResourceRemoved
		}
	}
	return nil
}

func (s *Service) validateWorkflowProjectResourceInputs(ctx context.Context, appID string, source model.WorkflowNode, stages []model.WorkflowStage) error {
	ctx = database.WithoutProjectResourceVisibility(ctx)
	proposed := newApplicationReferences()
	if err := proposed.workflow(source, stages); err != nil {
		return err
	}
	if err := s.removedWorkflowVariableReferences(ctx, appID, proposed); err != nil {
		s.catalogError(ctx, appID, "application_project_variable_inputs", err)
		return ErrApplicationProjectResourceUnavailable
	}
	refs := make(map[string][]string, len(proposed.ids))
	for kind := range proposed.ids {
		refs[kind] = proposed.ids.ids(kind)
	}
	return s.ValidateApplicationProjectResourceInputs(ctx, appID, refs)
}

// 名称引用先只查已移除候选，再按实际用途及环境匹配，避免将同名其他环境变量误当成本次引用。
func (s *Service) removedWorkflowVariableReferences(ctx context.Context, appID string, proposed *applicationReferences) error {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if len(proposed.variables) == 0 || scope.ProjectID == "" {
		return nil
	}
	names := []string{}
	for _, ref := range proposed.variables {
		names = append(names, ref.name)
	}
	var removed []model.DeliveryVariable
	if err := s.db.WithContext(ctx).Table("delivery_variables AS variable").Select("variable.uuid,variable.name,variable.usage,variable.kind,variable.environment_id").
		Joins("JOIN project_resource_exclusions removed ON removed.resource_id = variable.uuid AND removed.resource_kind = ? AND removed.project_id = variable.project_id AND removed.is_removed = ?", "delivery_variable", true).
		Where("variable.project_id = ? AND variable.deleted_at IS NULL AND variable.application_id IN ? AND variable.name IN ?", scope.ProjectID, []string{"", appID}, names).Find(&removed).Error; err != nil {
		return err
	}
	if len(removed) == 0 {
		return nil
	}
	planIDs := []string{}
	for _, ref := range proposed.variables {
		if ref.environmentID == "" && ref.planID != "" {
			planIDs = append(planIDs, ref.planID)
		}
	}
	if len(planIDs) > 0 {
		var environments []struct{ ID, EnvironmentID string }
		if err := s.db.WithContext(ctx).Table("deployment_plans AS plan").Select("plan.uuid AS id,target.environment_id").Joins("JOIN deployment_targets target ON target.uuid = plan.deployment_target_id AND target.project_id = plan.project_id").
			Where("plan.project_id = ? AND plan.uuid IN ? AND plan.deleted_at IS NULL", scope.ProjectID, planIDs).Scan(&environments).Error; err != nil {
			return err
		}
		byID := map[string]string{}
		for _, environment := range environments {
			byID[environment.ID] = environment.EnvironmentID
		}
		for i := range proposed.variables {
			if proposed.variables[i].environmentID == "" {
				proposed.variables[i].environmentID = byID[proposed.variables[i].planID]
			}
		}
	}
	for _, variable := range removed {
		for _, ref := range proposed.variables {
			if variableMatchesReference(variable, ref) {
				proposed.ids.add("delivery_variable", variable.ID)
				break
			}
		}
	}
	return nil
}

// 与取消项目关联共用项目行锁，防止校验后又并发移除新引用的访问资格。
func lockApplicationProjectReferences(ctx context.Context, tx *gorm.DB) error {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if scope.ProjectID == "" {
		return nil
	}
	var project model.Project
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid").First(&project, "uuid = ?", scope.ProjectID).Error
}

func applicationProjectTargetReferences(target deployment.TargetInput) map[string][]string {
	refs := newApplicationReferences()
	refs.target(&model.DeploymentTarget{Platform: target.Platform, EnvironmentID: target.EnvironmentID, HostID: target.HostID, HostIDs: target.HostIDs, RuntimeID: target.RuntimeID})
	result := map[string][]string{}
	for kind := range refs.ids {
		result[kind] = refs.ids.ids(kind)
	}
	return result
}
