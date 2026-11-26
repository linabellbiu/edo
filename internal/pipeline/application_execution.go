package pipeline

import (
	"context"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
)

func withRunApplicationExecutionAccess(ctx context.Context, run model.PipelineRun) context.Context {
	return access.WithApplicationExecutionAccess(ctx, access.RunApplicationExecutionAccess(run))
}

func (s *Service) checkApplicationExecutionGrant(ctx context.Context, db *gorm.DB, applicationID, actorID, permission string, grant access.ApplicationExecutionAccess) error {
	if grant == (access.ApplicationExecutionAccess{}) {
		return nil
	}
	if applicationID == grant.ApplicationID {
		authorization, err := access.FreshApplicationExecutionPermissions(db, ctx, actorID, grant)
		if err == nil && authorization.Permissions[permission] {
			return nil
		}
		if err != nil {
			s.logger.WarnContext(ctx, "复核应用跨项目操作失败", "operation", "application_execution_grant", "application_id", applicationID, "access_project_id", grant.ProjectID, "actor_id", actorID, "permission", permission, "err", err)
			return cicd.ErrExecutionAuthorization
		}
	}
	s.logger.WarnContext(ctx, "应用跨项目操作未获授权", "operation", "application_execution_grant", "application_id", applicationID, "access_project_id", grant.ProjectID, "actor_id", actorID, "permission", permission, "err", cicd.ErrExecutionAuthorization)
	return cicd.ErrExecutionAuthorization
}

func (s *Service) bindApplicationExecutionGrant(ctx context.Context, db *gorm.DB, run *model.PipelineRun, actorID string) error {
	grant := access.ApplicationExecutionAccessFromContext(ctx)
	if err := s.checkRunApplicationRequest(ctx, db, *run, actorID, "pipeline_run.execute"); err != nil {
		return err
	}
	run.AccessProjectID = grant.ProjectID
	run.ApplicationProjectAssignmentID = grant.AssignmentID
	return nil
}

func (s *Service) checkRunApplicationRequest(ctx context.Context, db *gorm.DB, run model.PipelineRun, actorID, permission string) error {
	if err := authorizeApplicationSuperuser(ctx, db, run.ApplicationID, permission); err != nil {
		s.logger.WarnContext(ctx, "超管流水线操作权限已失效", "operation", "application_superuser_run", "pipeline_run_id", run.ID, "actor_id", actorID, "err", err)
		return cicd.ErrExecutionAuthorization
	}
	grant := access.ApplicationExecutionAccessFromContext(ctx)
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if grant != (access.ApplicationExecutionAccess{}) &&
		(scope.UserID != actorID || scope.ProjectID != run.ProjectID || scope.DepartmentID != run.DepartmentID) {
		s.logger.WarnContext(ctx, "跨项目运行请求身份不一致", "operation", "application_run_request_identity", "pipeline_run_id", run.ID, "application_id", run.ApplicationID, "actor_id", actorID, "err", cicd.ErrExecutionAuthorization)
		return cicd.ErrExecutionAuthorization
	}
	return s.checkApplicationExecutionGrant(ctx, db, run.ApplicationID, actorID, permission, grant)
}

// 执行已有运行时不得用另一个项目的分配或替换已撤销的关系重新授权。
func (s *Service) checkRunApplicationContinuation(ctx context.Context, db *gorm.DB, run model.PipelineRun, actorID string) error {
	if err := authorizeApplicationSuperuser(ctx, db, run.ApplicationID, "pipeline_run.execute"); err != nil {
		s.logger.WarnContext(ctx, "超管流水线继续执行权限已失效", "operation", "application_superuser_continuation", "pipeline_run_id", run.ID, "actor_id", actorID, "err", err)
		return cicd.ErrExecutionAuthorization
	}
	request := access.ApplicationExecutionAccessFromContext(ctx)
	frozen := access.RunApplicationExecutionAccess(run)
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if request != (access.ApplicationExecutionAccess{}) && (request != frozen || scope.UserID != "" && scope.UserID != actorID) {
		s.logger.WarnContext(ctx, "流水线执行请求与原分配不一致", "operation", "application_run_continuation", "pipeline_run_id", run.ID, "application_id", run.ApplicationID, "actor_id", actorID, "err", cicd.ErrExecutionAuthorization)
		return cicd.ErrExecutionAuthorization
	}
	if actorID != run.CreatedBy {
		if err := s.checkRunApplicationRequest(ctx, db, run, actorID, "pipeline_run.execute"); err != nil {
			return err
		}
	}
	return s.checkFrozenApplicationExecutionGrant(ctx, db, run)
}

func (s *Service) checkFrozenApplicationExecutionGrant(ctx context.Context, db *gorm.DB, run model.PipelineRun) error {
	return s.checkApplicationExecutionGrant(ctx, db, run.ApplicationID, run.CreatedBy, "pipeline_run.execute", access.RunApplicationExecutionAccess(run))
}

// 应用锁与分配变更共用同一行；写入前必须复核锁后仍有效的分配和目标项目角色。
func (s *Service) authorizeAssignedApplicationMutation(ctx context.Context, tx *gorm.DB, applicationID, actorID, permission string) error {
	if err := authorizeApplicationSuperuser(ctx, tx, applicationID, permission); err != nil {
		s.logger.WarnContext(ctx, "超管应用修改权限已失效", "operation", "application_superuser_mutation", "application_id", applicationID, "actor_id", actorID, "err", err)
		return cicd.ErrExecutionAuthorization
	}
	grant := access.ApplicationExecutionAccessFromContext(ctx)
	if grant == (access.ApplicationExecutionAccess{}) {
		return nil
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if actorID == "" || scope.UserID != actorID {
		s.logger.WarnContext(ctx, "共享应用的修改身份不一致", "operation", "application_mutation_identity", "application_id", applicationID, "actor_id", actorID, "err", cicd.ErrExecutionAuthorization)
		return cicd.ErrExecutionAuthorization
	}
	return s.checkApplicationExecutionGrant(ctx, tx, applicationID, actorID, permission, grant)
}
