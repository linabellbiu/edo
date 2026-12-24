package pipeline

import (
	"context"
	"errors"
	"slices"
	"time"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// WorkflowReference 只接受已保存的流水线身份和版本，不使用客户端传来的任务配置。
type WorkflowReference struct {
	ID            string `json:"id" binding:"required,max=36"`
	ApplicationID string `json:"application_id" binding:"max=36"`
	Revision      uint64 `json:"revision" binding:"required"`
}

var (
	ErrWorkflowAlreadyLinked = errors.New("应用已关联这条流水线，请刷新后重试")
	ErrWorkflowDomainLink    = errors.New("流水线包含应用的域名注册任务，无法直接关联其他应用")
)

// LinkWorkflowApplications 一次提交的关联共同成功或回滚，原有运行始终使用自己的应用和流水线 ID。
func (s *Service) LinkWorkflowApplications(ctx context.Context, actorID string, ref WorkflowReference, targets []string) (string, error) {
	ids := slices.Clone(targets)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	var linkedID string
	err := s.withWorkflowDefinition(ctx, actorID, ref, ids, func(service *Service, definition *model.ReleaseWorkflowTemplate) error {
		if len(ids) == 0 {
			return ErrInvalidWorkflow
		}
		var count int64
		if err := service.db.Model(&model.ReleaseWorkflow{}).
			Where("workflow_template_id = ? AND application_id IN ?", definition.ID, ids).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrWorkflowAlreadyLinked
		}
		for _, id := range ids {
			if _, err := service.CreateApplicationWorkflow(ctx, id, actorID, WorkflowCreateInput{
				WorkflowTemplateID: definition.ID, ExpectedTemplateRevision: definition.Revision,
			}); err != nil {
				return err
			}
		}
		linkedID = definition.ID
		return nil
	})
	if err != nil {
		return "", err
	}
	return linkedID, nil
}

// 首次复用早期只在应用中保存的流程时，在同一事务内建立定义及关联。普通读取不写入。
func (s *Service) withWorkflowDefinition(ctx context.Context, actorID string, ref WorkflowReference, targets []string, link func(*Service, *model.ReleaseWorkflowTemplate) error) error {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	ctx = database.WithProjectResourceVisibility(ctx, database.ProjectResourceVisibility{
		ProjectID: scope.ProjectID, Tables: map[string]string{"applications": "application", "release_workflow_templates": "workflow_template"},
	})
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if scope.ProjectID == "" || scope.UserID != actorID || access.ApplicationExecutionAccessFromContext(ctx) != (access.ApplicationExecutionAccess{}) {
			return ErrAssignedApplicationResource
		}
		auth, err := access.FreshProjectPermissions(tx, ctx, actorID, scope.ProjectID)
		if err != nil {
			return err
		}
		if !auth.Permissions["workflow.read"] || !auth.Permissions["workflow.create"] || !auth.Permissions["application.read"] ||
			(ref.ApplicationID != "" && !auth.Permissions["workflow.update"]) {
			return access.ErrAccessDelegationDenied
		}
		if ref.ID == "" || ref.Revision == 0 {
			return ErrInvalidWorkflow
		}
		service := s.deliveryTransaction(tx)
		service.docker = s.docker.WithTransaction(tx)
		var definition model.ReleaseWorkflowTemplate
		ids := slices.Clone(targets)
		if ref.ApplicationID == "" {
			// 和启用版本同步保持相同锁顺序，先锁定义，再按 ID 锁应用。
			err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&definition, "project_id = ? AND uuid = ?", scope.ProjectID, ref.ID).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWorkflowTemplateNotFound
			}
			if err != nil {
				return err
			}
			if definition.Revision != ref.Revision || !definition.IsActive {
				return ErrWorkflowRevisionConflict
			}
		} else {
			if slices.Contains(ids, ref.ApplicationID) {
				return ErrWorkflowAlreadyLinked
			}
			ids = append(ids, ref.ApplicationID)
			slices.Sort(ids)
		}
		var apps []model.Application
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid").
			Where("project_id = ? AND uuid IN ?", scope.ProjectID, ids).Order("uuid").Find(&apps).Error; err != nil {
			return err
		}
		if len(apps) != len(ids) {
			return ErrApplicationNotFound
		}
		if ref.ApplicationID != "" {
			created, err := service.defineWorkflow(ctx, actorID, scope.ProjectID, ref)
			if err != nil {
				return err
			}
			return link(service, created)
		}
		return link(service, &definition)
	})
	if err != nil {
		s.logger.WarnContext(ctx, "关联流水线失败", "operation", "workflow_associate", "project_id", scope.ProjectID, "workflow_id", ref.ID, "application_count", len(targets), "err", err)
	}
	return err
}

func (s *Service) defineWorkflow(ctx context.Context, actorID, projectID string, ref WorkflowReference) (*model.ReleaseWorkflowTemplate, error) {
	var source model.ReleaseWorkflow
	err := s.db.Clauses(clause.Locking{Strength: "UPDATE"}).
		First(&source, "project_id = ? AND application_id = ? AND uuid = ?", projectID, ref.ApplicationID, ref.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrWorkflowNotFound
	}
	if err != nil {
		return nil, err
	}
	if source.Revision != ref.Revision || !source.IsActive || source.WorkflowTemplateID != "" {
		return nil, ErrWorkflowRevisionConflict
	}
	if workflowHasTaskType(source.Stages, model.WorkflowNodeRegisterDomain) {
		return nil, ErrWorkflowDomainLink
	}
	if err := s.validateWorkflowProjectResourceInputs(ctx, "", source.Source, source.Stages); err != nil {
		return nil, err
	}
	name, err := s.nextWorkflowTemplateName(ctx, source.Name)
	if err != nil {
		return nil, err
	}
	created, err := s.CreateWorkflowTemplate(ctx, actorID, WorkflowTemplateInput{WorkflowInput: WorkflowInput{
		Name: name, SchemaVersion: source.SchemaVersion, Activate: true, Source: source.Source, Stages: source.Stages,
	}})
	if err != nil {
		return nil, err
	}
	definition := created.WorkflowTemplate
	result := s.db.Model(&model.ReleaseWorkflow{}).
		Where("uuid = ? AND application_id = ? AND revision = ? AND workflow_template_id = ?", source.ID, source.ApplicationID, source.Revision, "").
		Updates(map[string]any{
			"workflow_template_id": definition.ID, "workflow_template_revision": definition.Revision,
			"revision": source.Revision + 1, "updated_by": actorID, "updated_at": time.Now().UTC(),
		})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrWorkflowRevisionConflict
	}
	return definition, nil
}
