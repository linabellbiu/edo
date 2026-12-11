package access

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

// ApplicationExecutionAccess 记录应用跨项目执行的授权来源。业务数据始终使用应用原项目范围。
type ApplicationExecutionAccess struct {
	ProjectID     string
	AssignmentID  string
	ApplicationID string
}

type applicationExecutionAccessKey struct{}

func WithApplicationExecutionAccess(ctx context.Context, grant ApplicationExecutionAccess) context.Context {
	return context.WithValue(ctx, applicationExecutionAccessKey{}, grant)
}

func ApplicationExecutionAccessFromContext(ctx context.Context) ApplicationExecutionAccess {
	grant, _ := ctx.Value(applicationExecutionAccessKey{}).(ApplicationExecutionAccess)
	return grant
}

func RunApplicationExecutionAccess(run model.PipelineRun) ApplicationExecutionAccess {
	if run.AccessProjectID == "" && run.ApplicationProjectAssignmentID == "" {
		return ApplicationExecutionAccess{}
	}
	return ApplicationExecutionAccess{ProjectID: run.AccessProjectID, AssignmentID: run.ApplicationProjectAssignmentID, ApplicationID: run.ApplicationID}
}

// FreshApplicationExecutionPermissions 用分配 UUID 复核本次执行；同一应用重新分配不会使旧运行恢复授权。
func FreshApplicationExecutionPermissions(db *gorm.DB, ctx context.Context, actorID string, grant ApplicationExecutionAccess) (*FreshProjectAuthorization, error) {
	owner, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || owner.ProjectID == "" || owner.DepartmentID == "" {
		return nil, ErrAccessDelegationDenied
	}
	if grant == (ApplicationExecutionAccess{}) {
		return FreshProjectPermissions(db, ctx, actorID, owner.ProjectID)
	}
	if grant.ProjectID == "" || grant.ProjectID == owner.ProjectID || grant.AssignmentID == "" || grant.ApplicationID == "" || actorID == "" {
		return nil, ErrAccessDelegationDenied
	}
	var target struct{ TargetDepartment string }
	err := db.WithContext(ctx).Table("application_project_assignments AS assignment").
		Select("CASE WHEN target.is_default = ? AND actor.is_superuser = ? THEN actor.department_id ELSE target.department_id END AS target_department", true, false).
		Joins("JOIN users AS actor ON actor.uuid = ?", actorID).
		Joins("JOIN applications AS app ON app.uuid = assignment.application_id").
		Joins("JOIN projects AS owner_project ON owner_project.uuid = app.project_id AND (owner_project.department_id = app.department_id OR owner_project.is_default = ?)", true).
		Joins("JOIN projects AS target ON target.uuid = assignment.target_project_id").
		Where("assignment.uuid = ? AND assignment.application_id = ? AND assignment.target_project_id = ?", grant.AssignmentID, grant.ApplicationID, grant.ProjectID).
		Where("app.project_id = ? AND app.department_id = ? AND app.deleted_at IS NULL", owner.ProjectID, owner.DepartmentID).
		Where("owner_project.is_active = ? AND target.is_active = ?", true, true).
		Where("target.is_default = ? OR actor.is_superuser = ? OR app.department_id = actor.department_id", false, true).
		Take(&target).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAccessDelegationDenied
	}
	if err != nil {
		return nil, fmt.Errorf("复核应用执行分配失败: %w", err)
	}
	targetContext := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, ProjectID: grant.ProjectID, DepartmentID: target.TargetDepartment})
	authorization, err := FreshProjectPermissions(db, targetContext, actorID, grant.ProjectID)
	if err != nil {
		return nil, err
	}
	if !authorization.Permissions["application.read"] {
		return nil, ErrAccessDelegationDenied
	}
	return authorization, nil
}
