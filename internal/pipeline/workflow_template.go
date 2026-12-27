package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/model"
)

var (
	ErrWorkflowTemplateExists           = errors.New("流水线方案名称已存在")
	ErrWorkflowTemplateRevisionConflict = errors.New("流水线方案已被其他人修改，请刷新后再保存")
	ErrWorkflowTemplateInUse            = errors.New("流水线方案仍被应用使用，不能删除")
)

type WorkflowTemplateInput struct {
	WorkflowInput
	Description string
}

type WorkflowTemplateResult struct {
	ReusableDeploymentPlanID string                         `json:"reusable_deployment_plan_id,omitempty"`
	WorkflowTemplate         *model.ReleaseWorkflowTemplate `json:"workflow_template"`
	Valid                    bool                           `json:"valid"`
	Issues                   []WorkflowIssue                `json:"issues"`
}

func (s *Service) CreateWorkflowTemplateFromPreset(ctx context.Context, actorID, presetKey, runtimeVersion string) (*WorkflowTemplateResult, error) {
	preset, ok := findWorkflowPreset(presetKey)
	if !ok {
		return nil, ErrInvalidWorkflow
	}
	var runtime WorkflowRuntimeVersion
	var err error
	if preset.language != "" {
		runtime, err = s.requirePreparedWorkflowRuntime(ctx, preset.language, runtimeVersion)
		if err != nil {
			return nil, err
		}
	}
	name, err := s.nextWorkflowTemplateName(ctx, preset.Name)
	if err != nil {
		if s.logger != nil {
			s.logger.Error("生成流水线方案默认名称失败", "operation", "workflow_template_preset_name", "preset_key", presetKey, "err", err)
		}
		return nil, errors.New("创建流水线方案失败")
	}
	workflow := defaultWorkflow(&model.Application{Name: name, Repository: model.GitRepository{DefaultBranch: "main"}}, actorID, time.Now().UTC())
	workflow.Name = name
	workflow.Stages = []model.WorkflowStage{}
	if preset.Key != workflowPresetBlank {
		workflow.Stages = buildWorkflowPresetStages(preset, runtime)
	}
	return s.CreateWorkflowTemplate(ctx, actorID, WorkflowTemplateInput{
		Description: preset.Description,
		WorkflowInput: WorkflowInput{
			SchemaVersion: model.WorkflowSchemaVersion,
			Name:          workflow.Name,
			Source:        workflow.Source,
			Stages:        workflow.Stages,
			Activate:      false,
		},
	})
}

func (s *Service) nextWorkflowTemplateName(ctx context.Context, base string) (string, error) {
	var names []string
	if err := s.db.WithContext(ctx).Unscoped().Model(&model.ReleaseWorkflowTemplate{}).Pluck("name", &names).Error; err != nil {
		return "", err
	}
	used := make(map[string]struct{}, len(names))
	for _, name := range names {
		used[name] = struct{}{}
	}
	if _, exists := used[base]; !exists {
		return base, nil
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s %d", base, suffix)
		if _, exists := used[candidate]; !exists {
			return candidate, nil
		}
	}
}

func (s *Service) ListWorkflowTemplates(ctx context.Context) ([]model.ReleaseWorkflowTemplate, error) {
	if _, err := s.deliveryScope(ctx); err != nil {
		s.logger.WarnContext(ctx, "读取流水线缺少当前项目", "operation", "workflow_template_list", "err", err)
		return nil, err
	}
	var templates []model.ReleaseWorkflowTemplate
	if err := s.db.WithContext(ctx).Order("name ASC").Find(&templates).Error; err != nil {
		return nil, fmt.Errorf("查询流水线方案失败: %w", err)
	}
	return templates, nil
}

func (s *Service) GetWorkflowTemplate(ctx context.Context, id string) (*WorkflowTemplateResult, error) {
	if _, err := s.deliveryScope(ctx); err != nil {
		s.logger.WarnContext(ctx, "读取流水线详情缺少当前项目", "operation", "workflow_template_get", "template_id", id, "err", err)
		return nil, err
	}
	var template model.ReleaseWorkflowTemplate
	if err := s.db.WithContext(ctx).First(&template, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrWorkflowTemplateNotFound
		}
		return nil, fmt.Errorf("读取流水线方案失败: %w", err)
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, template.Stages); err != nil {
		return nil, err
	}
	issues := s.validateWorkflowWithMode(ctx, nil, template.SchemaVersion, template.Source, template.Stages, workflowValidationConfiguration)
	return &WorkflowTemplateResult{WorkflowTemplate: &template, Valid: len(issues) == 0, Issues: issues}, nil
}

func (s *Service) ValidateWorkflowTemplate(ctx context.Context, input WorkflowTemplateInput) (*WorkflowTemplateResult, error) {
	if err := sanitizeWorkflowTemplateInput(&input); err != nil {
		return nil, err
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, input.Stages); err != nil {
		return nil, err
	}
	issues := s.validateWorkflowTemplate(ctx, input.SchemaVersion, input.Source, input.Stages)
	return &WorkflowTemplateResult{WorkflowTemplate: &model.ReleaseWorkflowTemplate{
		SchemaVersion: input.SchemaVersion, Name: input.Name, Description: input.Description,
		Revision: input.Revision, Source: input.Source, Stages: input.Stages,
	}, Valid: len(issues) == 0, Issues: issues}, nil
}

func (s *Service) CreateWorkflowTemplate(ctx context.Context, actorID string, input WorkflowTemplateInput) (*WorkflowTemplateResult, error) {
	if err := sanitizeWorkflowTemplateInput(&input); err != nil {
		return nil, err
	}
	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, input.Stages); err != nil {
		return nil, err
	}
	issues := s.validateWorkflowTemplate(ctx, input.SchemaVersion, input.Source, input.Stages)
	if hasWorkflowIssue(issues, "deployment_override_permission_denied") {
		return &WorkflowTemplateResult{Valid: false, Issues: issues}, ErrKubernetesTemplatePermission
	}
	if len(issues) > 0 && (input.Activate || hasWorkflowSaveBlockingIssue(issues)) {
		return &WorkflowTemplateResult{WorkflowTemplate: &model.ReleaseWorkflowTemplate{
			SchemaVersion: input.SchemaVersion, Name: input.Name, Description: input.Description,
			Source: input.Source, Stages: input.Stages,
		}, Valid: false, Issues: issues}, ErrInvalidWorkflow
	}
	if err := s.validateWorkflowNetworkChanges(ctx, s.db, nil, input.Stages); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	template := &model.ReleaseWorkflowTemplate{
		ID: uuid.NewString(), SchemaVersion: input.SchemaVersion, Name: input.Name, Description: input.Description,
		Revision: 1, IsActive: input.Activate, Source: input.Source, Stages: input.Stages,
		CreatedBy: actorID, UpdatedBy: actorID,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Create(template).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return nil, ErrWorkflowTemplateExists
		}
		return nil, fmt.Errorf("创建流水线方案失败: %w", err)
	}
	return &WorkflowTemplateResult{WorkflowTemplate: template, Valid: len(issues) == 0, Issues: issues}, nil
}

func (s *Service) SaveWorkflowTemplate(ctx context.Context, id, actorID string, input WorkflowTemplateInput) (*WorkflowTemplateResult, error) {
	var existingForValidation model.ReleaseWorkflowTemplate
	if err := s.db.WithContext(ctx).First(&existingForValidation, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrWorkflowTemplateNotFound
		}
		return nil, fmt.Errorf("读取流水线方案失败: %w", err)
	}
	if existingForValidation.Revision != input.Revision {
		return nil, ErrWorkflowTemplateRevisionConflict
	}
	if input.TaskID != "" {
		input.Name, input.Description = existingForValidation.Name, existingForValidation.Description
		if err := isolateWorkflowTaskSave(&input.WorkflowInput, existingForValidation.Source, existingForValidation.Stages); err != nil {
			return nil, s.workflowMutationError(ctx, "workflow_template_task_save", "", id, err)
		}
	}
	if err := sanitizeWorkflowTemplateInput(&input); err != nil {
		return nil, err
	}
	retainWorkflowPlanSnapshots(input.Stages, existingForValidation.Stages)

	if err := s.freezeWorkflowPlanDefaults(ctx, s.db, workflowSaveStages(input.WorkflowInput)); err != nil {
		return nil, err
	}
	mode := workflowValidationConfiguration
	if input.Activate {
		mode = workflowValidationTargets
	}
	issues := s.validateWorkflowWithMode(ctx, nil, input.SchemaVersion, input.Source, input.Stages, mode)
	saveIssues := workflowTaskSaveIssues(input.WorkflowInput, issues)
	if hasWorkflowIssue(saveIssues, "deployment_override_permission_denied") {
		return &WorkflowTemplateResult{Valid: false, Issues: saveIssues}, ErrKubernetesTemplatePermission
	}
	if len(saveIssues) > 0 && (input.Activate || hasWorkflowSaveBlockingIssue(saveIssues)) {
		return &WorkflowTemplateResult{WorkflowTemplate: &model.ReleaseWorkflowTemplate{
			ID: id, SchemaVersion: input.SchemaVersion, Name: input.Name,
			Description: input.Description, Revision: input.Revision,
			Source: input.Source, Stages: input.Stages,
		}, Valid: false, Issues: saveIssues}, ErrInvalidWorkflow
	}
	sourceJSON, _ := json.Marshal(input.Source)
	stagesJSON, _ := json.Marshal(input.Stages)
	now := time.Now().UTC()
	var saved model.ReleaseWorkflowTemplate
	var reusablePlanID string
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 锁定本模板后再读取当前版本。
		if err := tx.Model(&model.ReleaseWorkflowTemplate{}).Where("uuid = ?", id).
			UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
			return err
		}
		var existing model.ReleaseWorkflowTemplate
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing, "uuid = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWorkflowTemplateNotFound
			}
			return err
		}
		if existing.Revision != input.Revision {
			return ErrWorkflowTemplateRevisionConflict
		}
		retainWorkflowPlanSnapshots(input.Stages, existing.Stages)
		if err := s.validateWorkflowNetworkChanges(ctx, tx, existing.Stages, input.Stages); err != nil {
			return err
		}
		stagesJSON, _ = json.Marshal(input.Stages)
		result := tx.Model(&model.ReleaseWorkflowTemplate{}).
			Where("uuid = ? AND revision = ?", id, input.Revision).
			Updates(map[string]any{
				"schema_version": input.SchemaVersion, "name": input.Name, "description": input.Description,
				"source": string(sourceJSON), "stages": string(stagesJSON),
				"is_active": workflowActiveAfterSave(existing.IsActive, input.WorkflowInput), "revision": input.Revision + 1,
				"updated_by": actorID, "updated_at": now,
			})
		if result.Error != nil {
			if errors.Is(result.Error, gorm.ErrDuplicatedKey) {
				return ErrWorkflowTemplateExists
			}
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrWorkflowTemplateRevisionConflict
		}
		if err := tx.First(&saved, "uuid = ?", id).Error; err != nil {
			return err
		}
		var err error
		reusablePlanID, err = s.saveDeploymentShortcut(ctx, tx, actorID, input.WorkflowInput)
		if err != nil {
			return err
		}
		if saved.IsActive {
			return s.syncLinkedApplicationWorkflows(tx, &saved, actorID, now)
		}
		return nil
	})
	if err != nil {
		if s.logger != nil && !errors.Is(err, ErrWorkflowTemplateRevisionConflict) && !errors.Is(err, ErrWorkflowTemplateExists) {
			s.logger.Error("同步流水线方案失败", "operation", "workflow_template_sync", "workflow_template_id", id, "err", err)
		}
		return nil, err
	}
	return &WorkflowTemplateResult{WorkflowTemplate: &saved, Valid: len(issues) == 0, Issues: issues, ReusableDeploymentPlanID: reusablePlanID}, nil
}

func (s *Service) syncLinkedApplicationWorkflows(tx *gorm.DB, template *model.ReleaseWorkflowTemplate, actorID string, now time.Time) error {
	// 此查询只发现候选应用，不锁WF，也不把发现时的版本、名称或关联用作写入依据。
	var applicationIDs []string
	if err := tx.Model(&model.ReleaseWorkflow{}).Where("workflow_template_id = ?", template.ID).
		Distinct("application_id").Pluck("application_id", &applicationIDs).Error; err != nil {
		return err
	}
	if len(applicationIDs) == 0 {
		return nil
	}
	slices.Sort(applicationIDs)
	applicationIDs = slices.Compact(applicationIDs)
	for _, id := range applicationIDs {
		if err := lockWorkflowApplication(tx, id); err != nil {
			return err
		}
	}

	sourceJSON, err := json.Marshal(template.Source)
	if err != nil {
		return err
	}
	stagesJSON, err := json.Marshal(template.Stages)
	if err != nil {
		return err
	}
	for _, applicationID := range applicationIDs {
		var workflows []model.ReleaseWorkflow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("application_id = ? AND workflow_template_id = ?", applicationID, template.ID).
			Order("id ASC").Find(&workflows).Error; err != nil {
			return err
		}
		for _, workflow := range workflows {
			name, err := s.nextApplicationWorkflowName(tx.Statement.Context, tx, applicationID, workflow.ID, template.Name)
			if err != nil {
				return err
			}
			// map仅用于候选分配，最终仍按数据库collation做当前SQL检查。
			if err := workflowNameAvailable(tx, applicationID, workflow.ID, name); err != nil {
				return err
			}
			result := tx.Model(&model.ReleaseWorkflow{}).
				Where("uuid = ? AND application_id = ? AND workflow_template_id = ? AND revision = ? AND workflow_template_revision = ?",
					workflow.ID, applicationID, template.ID, workflow.Revision, workflow.WorkflowTemplateRevision).
				Updates(map[string]any{
					"name":           name,
					"schema_version": template.SchemaVersion,
					"source":         string(sourceJSON), "stages": string(stagesJSON),
					"workflow_template_revision": template.Revision,
					"revision":                   workflow.Revision + 1, "updated_by": actorID, "updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrWorkflowRevisionConflict
			}
			if err := detachInstanceWorkflow(tx, workflow, template.Stages); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) DeleteWorkflowTemplate(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var template model.ReleaseWorkflowTemplate
		if err := tx.First(&template, "uuid = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWorkflowTemplateNotFound
			}
			return err
		}
		var workflowCount int64
		if err := tx.Model(&model.ReleaseWorkflow{}).Where("workflow_template_id = ?", id).Count(&workflowCount).Error; err != nil {
			return err
		}
		if workflowCount > 0 {
			return ErrWorkflowTemplateInUse
		}
		if err := tx.Delete(&template).Error; err != nil {
			return fmt.Errorf("删除流水线方案失败: %w", err)
		}
		return nil
	})
}

func sanitizeWorkflowTemplateInput(input *WorkflowTemplateInput) error {
	input.Description = strings.TrimSpace(input.Description)
	if len([]rune(input.Description)) > 500 || workflowHasTaskType(input.Stages, model.WorkflowNodeRegisterDomain) {
		return ErrInvalidWorkflow
	}
	return sanitizeWorkflowInput(&input.WorkflowInput)
}

func (s *Service) validateWorkflowTemplate(ctx context.Context, schemaVersion uint16, source model.WorkflowNode, stages []model.WorkflowStage) []WorkflowIssue {
	return s.validateWorkflow(ctx, nil, schemaVersion, source, stages)
}

func (s *Service) newApplicationWorkflow(ctx context.Context, application *model.Application, actorID string, now time.Time) (*model.ReleaseWorkflow, error) {
	if application.WorkflowTemplateID == "" {
		if application.Repository.ID == "" {
			repository, err := s.repositories.Find(ctx, application.RepositoryID)
			if err != nil {
				return nil, ErrInvalidApplication
			}
			application.Repository = *repository
		}
		return defaultWorkflow(application, actorID, now), nil
	}
	var template model.ReleaseWorkflowTemplate
	if err := s.db.WithContext(ctx).First(&template, "uuid = ? AND is_active = ?", application.WorkflowTemplateID, true).Error; err != nil {
		return nil, ErrWorkflowTemplateNotFound
	}
	stages := cloneWorkflowStages(template.Stages)
	issues := s.validateWorkflow(ctx, application, template.SchemaVersion, template.Source, stages)
	if hasWorkflowIssue(issues, "invalid_deployment_plan_source") {
		s.logger.WarnContext(ctx, "创建流水线时模板中的部署方案不可用", "operation", "workflow_template_deployment_source", "template_id", template.ID, "err", ErrInvalidWorkflow)
		return nil, ErrInvalidWorkflow
	}
	return &model.ReleaseWorkflow{
		ID: uuid.NewString(), ApplicationID: application.ID,
		WorkflowTemplateID: template.ID, WorkflowTemplateRevision: template.Revision,
		SchemaVersion: template.SchemaVersion, Name: template.Name, Revision: 1,
		IsActive: len(issues) == 0, Source: template.Source, Stages: stages,
		CreatedBy: actorID, UpdatedBy: actorID, CreatedAt: now, UpdatedAt: now,
	}, nil
}
