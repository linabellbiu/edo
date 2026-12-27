package pipeline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
)

var (
	ErrInstanceEnvironmentName     = errors.New("最多创建 32 个实例环境，名称需为 1 到 32 个字符且不能重复")
	ErrInstanceEnvironmentWorkflow = errors.New("只能关联本应用中含已启用部署任务的流水线，每条流水线只能加入一个环境")
	ErrInstanceEnvironmentConflict = errors.New("实例环境已更新，请刷新后重新编辑")
)

func (s *Service) InstanceEnvironments(ctx context.Context, applicationID string) (model.InstanceEnvironmentSettings, error) {
	scope, err := s.deliveryScope(ctx)
	if err != nil {
		return model.InstanceEnvironmentSettings{}, err
	}
	return readInstanceEnvironments(s.db.WithContext(ctx), applicationID, scope.ProjectID, scope.DepartmentID, false)
}

// 流水线变更和环境管理共用应用行锁，防止已被删除的任务由旧草稿重新绑定。
func readInstanceEnvironments(tx *gorm.DB, id, projectID, departmentID string, lock bool) (model.InstanceEnvironmentSettings, error) {
	var app model.Application
	query := tx.Select("instance_environments").Where("uuid = ? AND project_id = ? AND department_id = ?", id, projectID, departmentID)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := query.Take(&app).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.InstanceEnvironmentSettings{}, ErrApplicationNotFound
	}
	if app.InstanceEnvironments.Environments == nil {
		app.InstanceEnvironments.Environments = []model.InstanceEnvironment{}
	}
	return app.InstanceEnvironments, err
}

func saveInstanceEnvironments(tx *gorm.DB, applicationID string, settings *model.InstanceEnvironmentSettings) error {
	settings.Revision++
	result := tx.Model(&model.Application{}).Where("uuid = ?", applicationID).
		Select("InstanceEnvironments").UpdateColumns(&model.Application{InstanceEnvironments: *settings})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrApplicationNotFound
	}
	return nil
}

func (s *Service) UpdateInstanceEnvironments(ctx context.Context, applicationID string, input model.InstanceEnvironmentSettings) (model.InstanceEnvironmentSettings, error) {
	scope, err := s.deliveryScope(ctx)
	if err != nil {
		return model.InstanceEnvironmentSettings{}, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := readInstanceEnvironments(tx, applicationID, scope.ProjectID, scope.DepartmentID, true)
		if err != nil {
			return err
		}
		if err = s.authorizeApplicationMutation(ctx, tx, applicationID, scope.UserID, "application.update"); err != nil {
			return err
		}
		if current.Revision != input.Revision {
			return ErrInstanceEnvironmentConflict
		}
		if err = validateInstanceEnvironments(tx, scope, applicationID, input.Environments); err != nil {
			return err
		}
		return saveInstanceEnvironments(tx, applicationID, &input)
	})
	if err != nil {
		return model.InstanceEnvironmentSettings{}, err
	}
	return input, nil
}

func validateInstanceEnvironments(tx *gorm.DB, scope database.DepartmentScope, applicationID string, environments []model.InstanceEnvironment) error {
	if environments == nil || len(environments) > 32 {
		return ErrInstanceEnvironmentName
	}
	names, assigned := map[string]bool{}, map[string]bool{}
	var ids []string
	for i := range environments {
		env := &environments[i]
		env.Name = strings.TrimSpace(env.Name)
		key := strings.ToLower(env.Name)
		if key == "" || utf8.RuneCountInString(env.Name) > 32 || strings.IndexFunc(env.Name, unicode.IsControl) >= 0 || names[key] {
			return ErrInstanceEnvironmentName
		}
		names[key] = true
		if env.WorkflowIDs == nil {
			env.WorkflowIDs = []string{}
		}
		for _, id := range env.WorkflowIDs {
			if id == "" || len(id) > 36 || assigned[id] {
				return ErrInstanceEnvironmentWorkflow
			}
			assigned[id] = true
			ids = append(ids, id)
		}
	}
	for batch := range slices.Chunk(ids, 100) {
		var flows []model.ReleaseWorkflow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("uuid", "stages").
			Where("application_id = ? AND project_id = ? AND department_id = ? AND uuid IN ?", applicationID, scope.ProjectID, scope.DepartmentID, batch).
			Find(&flows).Error; err != nil {
			return err
		}
		if len(flows) != len(batch) {
			return ErrInstanceEnvironmentWorkflow
		}
		for _, flow := range flows {
			if !assigned[flow.ID] || !hasInstanceDeployment(flow.Stages) {
				return ErrInstanceEnvironmentWorkflow
			}
		}
	}
	return nil
}

func hasInstanceDeployment(stages []model.WorkflowStage) bool {
	for _, stage := range stages {
		for _, task := range stage.Tasks {
			if task.Type == model.WorkflowNodeDeploy && !task.Disabled {
				return true
			}
		}
	}
	return false
}

// 失去最后一个部署任务时解除关联，保留空环境、已部署资源以及历史记录。
func detachInstanceWorkflow(tx *gorm.DB, flow model.ReleaseWorkflow, next []model.WorkflowStage) error {
	if hasInstanceDeployment(next) || !hasInstanceDeployment(flow.Stages) {
		return nil
	}
	settings, err := readInstanceEnvironments(tx, flow.ApplicationID, flow.ProjectID, flow.DepartmentID, true)
	if err != nil {
		return err
	}
	for i := range settings.Environments {
		env := &settings.Environments[i]
		if index := slices.Index(env.WorkflowIDs, flow.ID); index >= 0 {
			env.WorkflowIDs = slices.Delete(env.WorkflowIDs, index, index+1)
			return saveInstanceEnvironments(tx, flow.ApplicationID, &settings)
		}
	}
	return nil
}
