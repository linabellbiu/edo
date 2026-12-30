package pipeline

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/repository"
)

func checkState(status model.PipelineRunStatus) string {
	switch status {
	case model.PipelineRunSucceeded:
		return "success"
	case model.PipelineRunFailed:
		return "failure"
	case model.PipelineRunCanceled, model.PipelineRunSkipped:
		return "error"
	}
	return "pending"
}

func (s *Service) RunRepositoryChecks(ctx context.Context, wake database.QueueSignal) {
	wake.RunScheduled(ctx, func(changed bool) (time.Time, error) {
		next, err := s.reconcileRepositoryChecks(ctx, changed)
		if err != nil && ctx.Err() == nil {
			s.logger.Error("同步仓库检查结果失败", "operation", "repository_checks_reconcile", "err", err)
		}
		return next, err
	})
}

func (s *Service) ReconcileRepositoryChecks(ctx context.Context) error {
	_, err := s.reconcileRepositoryChecks(ctx, true)
	return err
}

// 运行提交时生成回写任务，定时重试只读已生成的任务，不重复扫描运行历史。
func (s *Service) reconcileRepositoryChecks(ctx context.Context, changed bool) (time.Time, error) {
	if changed {
		if err := s.enqueueRepositoryChecks(ctx); err != nil {
			return time.Time{}, err
		}
	}
	const batchSize = 50
	var items []model.RepositoryCheckDelivery
	if err := s.db.WithContext(ctx).Where("status = ? AND next_attempt_at IS NOT NULL", "pending").
		Order("next_attempt_at, id").Limit(batchSize + 1).Find(&items).Error; err != nil {
		return time.Time{}, err
	}
	var next time.Time
	for i, item := range items {
		at := item.NextAttemptAt
		if i < batchSize && !at.After(time.Now()) {
			var err error
			at, err = s.deliverRepositoryCheck(ctx, item)
			if err != nil {
				return time.Time{}, err
			}
		}
		if !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next, nil
}

func (s *Service) enqueueRepositoryChecks(ctx context.Context) error {
	const batchSize = 100
	var after uint64
	for {
		var runs []model.PipelineRun
		if err := s.db.WithContext(ctx).Select("id", "uuid", "project_id", "department_id", "workflow_id", "commit_sha", "status").
			Where("id > ? AND status_writeback = ? AND repository_check_state <> "+repository.ExpectedCheckStateSQL, after, true).
			Order("id ASC").Limit(batchSize).Find(&runs).Error; err != nil {
			return err
		}
		for _, run := range runs {
			scope := database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: run.ProjectID, DepartmentID: run.DepartmentID})
			state := checkState(run.Status)
			err := s.db.WithContext(scope).Transaction(func(tx *gorm.DB) error {
				// 先锁定并推进当前运行的写回状态；后续失败会与记录入队一并回滚。
				claimed := tx.Model(&model.PipelineRun{}).
					Where("uuid = ? AND status = ? AND status_writeback = ? AND repository_check_state <> ?", run.ID, run.Status, true, state).
					UpdateColumn("repository_check_state", state)
				if claimed.Error != nil || claimed.RowsAffected != 1 {
					return claimed.Error
				}
				var link model.PipelineRunRepository
				if err := tx.First(&link, "pipeline_run_id = ?", run.ID).Error; err != nil {
					return err
				}
				item := model.RepositoryCheckDelivery{ID: uuid.NewString(), ProjectID: run.ProjectID, DepartmentID: run.DepartmentID, PipelineRunID: run.ID, RepositoryID: link.RepositoryID, CommitSHA: run.CommitSHA, Context: "edo/" + run.WorkflowID, State: state, DeliveryKey: strings.TrimPrefix(sha256Digest([]byte(run.ID+":"+state)), "sha256:"), Status: "pending", NextAttemptAt: time.Now().UTC()}
				if err := repository.LockReference(tx, link.RepositoryID); err != nil {
					if !errors.Is(err, repository.ErrRepositoryNotFound) {
						return err
					}
					// 旧数据的仓库不存在时保留失败结果，不阻塞其他运行的写回。
					s.logger.WarnContext(ctx, "仓库检查结果无法回写", "operation", "repository_check_deliver", "run_id", run.ID, "repository_id", link.RepositoryID, "err", err)
					item.Status, item.Message = "failed", "代码仓库已不可用，无法回写检查结果"
				}
				return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&item).Error
			})
			if err != nil {
				return err
			}
		}
		if len(runs) < batchSize {
			return nil
		}
		after = runs[len(runs)-1].RowID
	}
}

func (s *Service) deliverRepositoryCheck(ctx context.Context, item model.RepositoryCheckDelivery) (time.Time, error) {
	scope := database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: item.ProjectID, DepartmentID: item.DepartmentID})
	var run model.PipelineRun
	if err := s.db.WithContext(scope).First(&run, "uuid = ?", item.PipelineRunID).Error; err != nil {
		return time.Time{}, err
	}
	var newer int64
	if err := s.db.WithContext(scope).Model(&model.PipelineRun{}).Where("workflow_id = ? AND commit_sha = ? AND id > ? AND status_writeback = ?", run.WorkflowID, run.CommitSHA, run.RowID, true).Count(&newer).Error; err != nil {
		return time.Time{}, err
	}
	status, message := "delivered", "检查结果已回写"
	var err error
	if checkState(run.Status) != item.State || newer > 0 {
		status, message = "obsolete", "已有更新的检查状态"
	} else if s.repositories == nil {
		err = ErrPipelineExecutionUnavailable
	} else {
		err = s.repositories.WriteCheckStatus(credential.WithApplicationID(scope, run.ApplicationID), item.RepositoryID, item.CommitSHA, item.Context, item.State)
	}
	attempts := item.Attempts + 1
	if err != nil {
		status, message = "pending", "检查结果回写失败，稍后重试"
		var response *repository.CheckStatusError
		if errors.Is(err, credential.ErrApplicationCredentialScope) {
			status, message = "failed", credential.ErrApplicationCredentialScope.Error()
		} else if attempts >= 4 || errors.Is(err, repository.ErrInvalidRepository) || errors.Is(err, repository.ErrRepositoryNotFound) || errors.Is(err, repository.ErrCheckCredentials) || (errors.As(err, &response) && response.Permanent()) {
			status, message = "failed", "检查结果回写失败，请检查仓库 API 令牌和权限"
		}
		s.logger.ErrorContext(ctx, "回写仓库检查结果失败", "operation", "repository_check_deliver", "run_id", run.ID, "attempt", attempts, "err", err)
	}
	delay := time.Duration(1<<attempts) * 15 * time.Second
	next := time.Now().UTC().Add(delay)
	if err := s.db.WithContext(scope).Model(&model.RepositoryCheckDelivery{}).Where("uuid = ? AND status = ? AND attempts = ?", item.ID, "pending", item.Attempts).Updates(map[string]any{"status": status, "message": message, "attempts": attempts, "next_attempt_at": next}).Error; err != nil {
		return time.Time{}, err
	}
	if err := s.db.WithContext(scope).Model(&model.PipelineRun{}).Where("uuid = ?", run.ID).Update("updated_at", time.Now().UTC()).Error; err != nil {
		return time.Time{}, err
	}
	s.realtime.Changed(scope, "pipeline_runs", run.ID)
	if status == "pending" {
		return next, nil
	}
	return time.Time{}, nil
}
