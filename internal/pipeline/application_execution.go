package pipeline

import (
	"context"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/cicd"
	"edo/internal/model"
)

func withRunApplicationExecutionAccess(ctx context.Context, run model.PipelineRun) context.Context {
	return access.WithApplicationExecutionAccess(ctx, access.RunApplicationExecutionAccess(run))
}

// 旧运行保留分配标识用于审计，不能用它继续执行或创建新运行。
func (s *Service) rejectDelegatedExecution(ctx context.Context, applicationID, actorID, permission string, grant access.ApplicationExecutionAccess) error {
	if grant == (access.ApplicationExecutionAccess{}) {
		return nil
	}
	s.logger.WarnContext(ctx, "应用分配不能授权跨项目操作", "operation", "application_execution_grant", "application_id", applicationID, "access_project_id", grant.ProjectID, "actor_id", actorID, "permission", permission, "err", cicd.ErrExecutionAuthorization)
	return cicd.ErrExecutionAuthorization
}

func (s *Service) checkRunApplicationRequest(ctx context.Context, db *gorm.DB, run model.PipelineRun, actorID, permission string) error {
	if err := authorizeApplicationSuperuser(ctx, db, run.ApplicationID, permission); err != nil {
		s.logger.WarnContext(ctx, "超管流水线操作权限已失效", "operation", "application_superuser_run", "pipeline_run_id", run.ID, "actor_id", actorID, "err", err)
		return cicd.ErrExecutionAuthorization
	}
	return s.rejectDelegatedExecution(ctx, run.ApplicationID, actorID, permission, access.ApplicationExecutionAccessFromContext(ctx))
}

func (s *Service) checkRunApplicationContinuation(ctx context.Context, db *gorm.DB, run model.PipelineRun, actorID string) error {
	if err := s.checkRunApplicationRequest(ctx, db, run, actorID, "pipeline_run.execute"); err != nil {
		return err
	}
	return s.checkFrozenApplicationExecutionGrant(ctx, run)
}

func (s *Service) checkFrozenApplicationExecutionGrant(ctx context.Context, run model.PipelineRun) error {
	return s.rejectDelegatedExecution(ctx, run.ApplicationID, run.CreatedBy, "pipeline_run.execute", access.RunApplicationExecutionAccess(run))
}

// 持有应用锁时重新核对身份，拒绝旧分配上下文。
func (s *Service) authorizeApplicationMutation(ctx context.Context, tx *gorm.DB, applicationID, actorID, permission string) error {
	if err := authorizeApplicationSuperuser(ctx, tx, applicationID, permission); err != nil {
		s.logger.WarnContext(ctx, "超管应用修改权限已失效", "operation", "application_superuser_mutation", "application_id", applicationID, "actor_id", actorID, "err", err)
		return cicd.ErrExecutionAuthorization
	}
	return s.rejectDelegatedExecution(ctx, applicationID, actorID, permission, access.ApplicationExecutionAccessFromContext(ctx))
}
