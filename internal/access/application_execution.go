package access

import (
	"context"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

// ApplicationExecutionAccess 保留历史运行的授权来源，防止升级后将跨项目任务当成项目内任务。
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

// FreshApplicationExecutionPermissions 只核验当前项目的操作。应用分配不能作为发布授权，历史任务也不能继续借用它。
func FreshApplicationExecutionPermissions(db *gorm.DB, ctx context.Context, actorID string, grant ApplicationExecutionAccess) (*FreshProjectAuthorization, error) {
	owner, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || owner.ProjectID == "" || owner.DepartmentID == "" {
		return nil, ErrAccessDelegationDenied
	}
	if grant != (ApplicationExecutionAccess{}) {
		return nil, ErrAccessDelegationDenied
	}
	return FreshProjectPermissions(db, ctx, actorID, owner.ProjectID)
}
