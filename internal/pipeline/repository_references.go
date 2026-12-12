package pipeline

import (
	"errors"
	"log/slog"
	"maps"
	"slices"

	"gorm.io/gorm"

	"edo/internal/credential"
	"edo/internal/model"
	"edo/internal/repository"
)

var ErrPipelineRepositoryUnavailable = errors.New("代码仓库已不可用，请重新选择代码版本")

type runRepositoryOwner struct {
	projectID, creatorID string
	conflictingProjects  bool
}

type runRepositoryOwners map[string]runRepositoryOwner

// 同一发布计划内，一个仓库可以被若干应用使用。创建人不同时，只能使用项目令牌。
func (owners runRepositoryOwners) add(app *model.Application, components []model.PipelineRunRepository) {
	for _, component := range components {
		owner, exists := owners[component.RepositoryID]
		if !exists {
			owner.projectID, owner.creatorID = app.ProjectID, app.CreatedBy
		} else if owner.projectID != app.ProjectID {
			owner.conflictingProjects = true
		} else if owner.creatorID != app.CreatedBy {
			owner.creatorID = ""
		}
		owners[component.RepositoryID] = owner
	}
}

// 锁住本次实际保存的仓库，再核对其当前令牌，防止预览之后仓库已删除或改用其他人的个人令牌。
func (owners runRepositoryOwners) lock(tx *gorm.DB) error {
	for _, id := range slices.Sorted(maps.Keys(owners)) {
		owner := owners[id]
		if owner.conflictingProjects {
			slog.WarnContext(tx.Statement.Context, "同一仓库关联的应用归属项目不一致", "operation", "pipeline_repository_owner_conflict", "repository_id", id, "err", credential.ErrApplicationCredentialScope)
			return credential.ErrApplicationCredentialScope
		}
		repo, err := repository.LockReferenceWithCredentials(tx, id)
		if err != nil {
			if errors.Is(err, repository.ErrRepositoryNotFound) {
				slog.WarnContext(tx.Statement.Context, "冻结流水线仓库引用失败", "operation", "pipeline_repository_reference_lock", "repository_id", id, "err", err)
				return ErrPipelineRepositoryUnavailable
			}
			return err
		}
		if err := credential.ValidateApplicationRepository(tx, repo, owner.projectID, owner.creatorID); err != nil {
			return err
		}
	}
	return nil
}

func createPipelineRunRepositories(tx *gorm.DB, app *model.Application, components []model.PipelineRunRepository) error {
	owners := make(runRepositoryOwners, len(components))
	owners.add(app, components)
	if err := owners.lock(tx); err != nil {
		return err
	}
	return tx.Create(&components).Error
}
