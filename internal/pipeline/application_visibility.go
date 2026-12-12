package pipeline

import (
	"context"
	"errors"
	"log/slog"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

// ApplicationResourceAccess 由准确资源编号、有效超管身份或项目分配解析，不能来自客户端声明。
type ApplicationResourceAccess struct {
	ApplicationID, OwnerProjectID, OwnerDepartmentID, RepositoryID string
	AccessProjectID, AssignmentID                                  string
	Superuser                                                      bool
	userID                                                         string
	authVersion                                                    uint64
}

func (a ApplicationResourceAccess) DataContext(ctx context.Context) context.Context {
	if a.AssignmentID == "" && !a.Superuser {
		return ctx
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	owner := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: scope.UserID, ProjectID: a.OwnerProjectID, DepartmentID: a.OwnerDepartmentID})
	if a.Superuser {
		return context.WithValue(database.WithDeploymentInfrastructure(owner), applicationSuperuserKey{}, a)
	}
	return access.WithApplicationExecutionAccess(owner, access.ApplicationExecutionAccess{ProjectID: a.AccessProjectID, AssignmentID: a.AssignmentID, ApplicationID: a.ApplicationID})
}

type applicationSuperuserKey struct{}

// 超管跨项目只切换准确应用的数据范围，写入和持续读取仍复核当前数据库身份。
func authorizeApplicationSuperuser(ctx context.Context, db *gorm.DB, applicationID, permission string) error {
	resource, exists := ctx.Value(applicationSuperuserKey{}).(ApplicationResourceAccess)
	if !exists {
		return nil
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if !resource.Superuser || resource.ApplicationID != applicationID || resource.userID != scope.UserID ||
		resource.OwnerProjectID != scope.ProjectID || resource.OwnerDepartmentID != scope.DepartmentID {
		return access.ErrAccessDelegationDenied
	}
	current, err := access.FreshProjectPermissions(db, ctx, scope.UserID, scope.ProjectID)
	if err != nil {
		return err
	}
	if !current.User.IsSuperuser || current.User.AuthVersion != resource.authVersion || !current.Permissions[permission] {
		return access.ErrAccessDelegationDenied
	}
	return nil
}

func (s *Service) ResolveApplicationResourceAccess(ctx context.Context, applicationID string) (ApplicationResourceAccess, error) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" {
		return ApplicationResourceAccess{}, ErrApplicationNotFound
	}
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: scope.UserID, AllDepartments: true})
	var app model.Application
	if err := s.db.WithContext(neutral).Select("uuid", "project_id", "department_id", "repository_id").First(&app, "uuid = ?", applicationID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ApplicationResourceAccess{}, ErrApplicationNotFound
		}
		return ApplicationResourceAccess{}, err
	}
	result := ApplicationResourceAccess{ApplicationID: app.ID, OwnerProjectID: app.ProjectID, OwnerDepartmentID: app.DepartmentID, RepositoryID: app.RepositoryID, AccessProjectID: scope.ProjectID}
	if app.ProjectID == scope.ProjectID && app.DepartmentID == scope.DepartmentID {
		allowed, err := s.ownerApplicationAssociated(ctx, app.ID)
		if err != nil {
			return ApplicationResourceAccess{}, err
		}
		if !allowed {
			return ApplicationResourceAccess{}, ErrApplicationNotFound
		}
		return result, nil
	}
	current, err := access.FreshProjectPermissions(s.db, ctx, scope.UserID, scope.ProjectID)
	if err != nil {
		return ApplicationResourceAccess{}, err
	}
	if current.User.IsSuperuser {
		result.Superuser, result.userID, result.authVersion = true, current.User.ID, current.User.AuthVersion
		return result, nil
	}
	var assignment model.ApplicationProjectAssignment
	err = s.db.WithContext(neutral).Where("application_id = ? AND target_project_id = ?", app.ID, scope.ProjectID).First(&assignment).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ApplicationResourceAccess{}, ErrApplicationNotFound
		}
		return ApplicationResourceAccess{}, err
	}
	result.AssignmentID = assignment.ID
	if !s.CheckApplicationResourceAccess(ctx, result, "application.read") {
		return ApplicationResourceAccess{}, ErrApplicationNotFound
	}
	return result, nil
}

func (s *Service) ResolveRunResourceAccess(ctx context.Context, runID string) (ApplicationResourceAccess, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: scope.UserID, AllDepartments: true})
	var run model.PipelineRun
	if err := s.db.WithContext(neutral).Select("application_id", "project_id", "department_id").First(&run, "uuid = ?", runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ApplicationResourceAccess{}, ErrPipelineRunNotFound
		}
		return ApplicationResourceAccess{}, err
	}
	// 归档应用的原项目仍能读历史；共享项目必须继续核对未删除应用的有效分配。
	if run.ProjectID == scope.ProjectID && run.DepartmentID == scope.DepartmentID {
		allowed, err := s.ownerApplicationAssociated(ctx, run.ApplicationID)
		if err != nil {
			return ApplicationResourceAccess{}, err
		}
		if !allowed {
			return ApplicationResourceAccess{}, ErrPipelineRunNotFound
		}
		return ApplicationResourceAccess{ApplicationID: run.ApplicationID, OwnerProjectID: run.ProjectID, OwnerDepartmentID: run.DepartmentID, AccessProjectID: scope.ProjectID}, nil
	}
	if resource, admin, err := s.resolveApplicationSuperuser(ctx, ApplicationResourceAccess{ApplicationID: run.ApplicationID, OwnerProjectID: run.ProjectID, OwnerDepartmentID: run.DepartmentID, AccessProjectID: scope.ProjectID}); err != nil || admin {
		return resource, err
	}
	result, err := s.ResolveApplicationResourceAccess(ctx, run.ApplicationID)
	if errors.Is(err, ErrApplicationNotFound) {
		err = ErrPipelineRunNotFound
	}
	return result, err
}

func (s *Service) resolveApplicationSuperuser(ctx context.Context, resource ApplicationResourceAccess) (ApplicationResourceAccess, bool, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	current, err := access.FreshProjectPermissions(s.db, ctx, scope.UserID, scope.ProjectID)
	if err != nil {
		return ApplicationResourceAccess{}, false, err
	}
	if current.User.IsSuperuser {
		resource.Superuser, resource.userID, resource.authVersion = true, current.User.ID, current.User.AuthVersion
		return resource, true, nil
	}
	return resource, false, nil
}

func (s *Service) CheckApplicationResourceAccess(ctx context.Context, resource ApplicationResourceAccess, permission string) bool {
	if resource.Superuser {
		err := authorizeApplicationSuperuser(resource.DataContext(ctx), s.db, resource.ApplicationID, permission)
		if err != nil {
			s.logger.WarnContext(ctx, "超管应用跨项目权限复核失败", "operation", "application_superuser_access", "application_id", resource.ApplicationID, "access_project_id", resource.AccessProjectID, "err", err)
		}
		return err == nil
	}
	if resource.AssignmentID == "" {
		allowed, err := s.ownerApplicationAssociated(ctx, resource.ApplicationID)
		if err != nil {
			s.logger.WarnContext(ctx, "复核应用项目关联失败", "operation", "application_owner_association", "application_id", resource.ApplicationID, "project_id", resource.AccessProjectID, "err", err)
		}
		return err == nil && allowed
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	owner := resource.DataContext(ctx)
	grant := access.ApplicationExecutionAccessFromContext(owner)
	current, err := access.FreshApplicationExecutionPermissions(s.db, owner, scope.UserID, grant)
	if err != nil {
		logger := s.logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.WarnContext(ctx, "应用分配访问复核失败", "operation", "application_assignment_access", "application_id", resource.ApplicationID, "access_project_id", resource.AccessProjectID, "user_id", scope.UserID, "err", err)
		return false
	}
	return current.Permissions["application.read"] && current.Permissions[permission]
}

type applicationVisibilityKey struct{}
type applicationVisibility struct {
	projectID, departmentID string
	permissions             map[string]bool
	allDepartments          bool
}

// applicationReadContext 只用于已鉴权的应用入口；通用目录和后台采集仍使用原项目范围。
func (s *Service) applicationReadContext(ctx context.Context, permission string) (context.Context, error) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || scope.UserID == "" {
		return nil, access.ErrAccessDelegationDenied
	}
	current, err := access.FreshProjectPermissions(s.db, ctx, scope.UserID, scope.ProjectID)
	if err != nil || !current.Permissions[permission] {
		if err == nil {
			err = access.ErrAccessDelegationDenied
		}
		logger := s.logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.WarnContext(ctx, "读取分配应用的权限复核失败", "operation", "application_visibility", "project_id", scope.ProjectID, "user_id", scope.UserID, "err", err)
		return nil, err
	}
	visible := applicationVisibility{scope.ProjectID, scope.DepartmentID, current.Permissions, current.User.IsSuperuser && scope.ProjectID == database.GlobalDefaultProjectID()}
	ctx = context.WithValue(ctx, applicationVisibilityKey{}, visible)
	return database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: scope.UserID, AllDepartments: true}), nil
}

// visibleApplicationRows 对根查询应用一个批量 EXISTS；预加载仅由已选应用或运行的准确编号派生。
func visibleApplicationRows(ctx context.Context, query *gorm.DB, table, applicationColumn string) *gorm.DB {
	visible, enabled := ctx.Value(applicationVisibilityKey{}).(applicationVisibility)
	if !enabled {
		return query
	}
	owner := "(" + table + ".project_id = ? AND (" + table + ".department_id = ? OR ?) AND NOT EXISTS (SELECT 1 FROM project_resource_exclusions removed WHERE removed.project_id = ? AND removed.resource_kind = 'application' AND removed.resource_id = " + applicationColumn + " AND removed.is_removed = ?))"
	args := []any{visible.projectID, visible.departmentID, visible.allDepartments, visible.projectID, true}
	if !visible.permissions["application.read"] {
		return query.Where(owner, args...)
	}
	shared := applicationColumn + ` IN (
		SELECT app.uuid FROM applications app
		JOIN application_project_assignments assignment ON assignment.application_id = app.uuid
		JOIN projects owner_project ON owner_project.uuid = app.project_id AND (owner_project.department_id = app.department_id OR owner_project.is_default = TRUE)
		JOIN projects target ON target.uuid = assignment.target_project_id
		WHERE assignment.target_project_id = ? AND (target.department_id = ? OR target.is_default = TRUE)
		AND (target.is_default = FALSE OR app.department_id = ? OR ?)
		AND target.is_active = ? AND owner_project.is_active = ? AND app.deleted_at IS NULL)`
	args = append(args, visible.projectID, visible.departmentID, visible.departmentID, visible.allDepartments, true, true)
	return query.Where("("+owner+" OR "+shared+")", args...)
}

// 项目关联只控制用户入口，已获准的应用依赖读取和后台任务继续使用真实归属。
func (s *Service) ownerApplicationAssociated(ctx context.Context, applicationID string) (bool, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.ProjectResourceExclusion{}).Where("project_id = ? AND resource_kind = ? AND resource_id = ? AND is_removed = ?", scope.ProjectID, "application", applicationID, true).Count(&count).Error; err != nil {
		return false, err
	}
	if count == 0 {
		return true, nil
	}
	current, err := access.FreshProjectPermissions(s.db, ctx, scope.UserID, scope.ProjectID)
	if err != nil {
		return false, err
	}
	return current.User.IsSuperuser, nil
}

func decorateVisibleApplication(ctx context.Context, app *model.Application) {
	visible, enabled := ctx.Value(applicationVisibilityKey{}).(applicationVisibility)
	if !enabled || app == nil {
		return
	}
	app.OwnerProjectID, app.AccessProjectID = app.ProjectID, visible.projectID
	app.IsShared = app.ProjectID != visible.projectID
	if !app.IsShared {
		return
	}
	// 分配的是应用操作，不附带原项目仓库的凭据管理入口或内部连接配置。
	repository := app.Repository
	app.Repository = model.GitRepository{ID: repository.ID, Name: repository.Name, Provider: repository.Provider, DefaultBranch: repository.DefaultBranch, IsActive: repository.IsActive, ProjectID: repository.ProjectID, DepartmentID: repository.DepartmentID}
	if !visible.permissions["workflow.read"] {
		for i := range app.Workflows {
			workflow := &app.Workflows[i]
			workflow.Stages = nil
			workflow.Source.Config = model.WorkflowNodeConfig{}
			workflow.WorkflowTemplate = nil
		}
	}
}

func (s *Service) ResolveArtifactResourceAccess(ctx context.Context, artifactID string) (ApplicationResourceAccess, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: scope.UserID, AllDepartments: true})
	var item model.Artifact
	if err := s.db.WithContext(neutral).Select("application_id", "project_id", "department_id").First(&item, "uuid = ?", artifactID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ApplicationResourceAccess{}, ErrApplicationNotFound
		}
		return ApplicationResourceAccess{}, err
	}
	if item.ProjectID == scope.ProjectID && item.DepartmentID == scope.DepartmentID {
		allowed, err := s.ownerApplicationAssociated(ctx, item.ApplicationID)
		if err != nil {
			return ApplicationResourceAccess{}, err
		}
		if !allowed {
			return ApplicationResourceAccess{}, ErrApplicationNotFound
		}
		return ApplicationResourceAccess{ApplicationID: item.ApplicationID, OwnerProjectID: item.ProjectID, OwnerDepartmentID: item.DepartmentID, AccessProjectID: scope.ProjectID}, nil
	}
	if resource, admin, err := s.resolveApplicationSuperuser(ctx, ApplicationResourceAccess{ApplicationID: item.ApplicationID, OwnerProjectID: item.ProjectID, OwnerDepartmentID: item.DepartmentID, AccessProjectID: scope.ProjectID}); err != nil || admin {
		return resource, err
	}
	resource, err := s.ResolveApplicationResourceAccess(ctx, item.ApplicationID)
	if err == nil && (resource.OwnerProjectID != item.ProjectID || resource.OwnerDepartmentID != item.DepartmentID) {
		err = ErrApplicationNotFound
	}
	return resource, err
}

func (s *Service) ListAccessibleApplications(ctx context.Context) ([]model.Application, error) {
	reader, err := s.applicationReadContext(ctx, "application.read")
	if err != nil {
		return nil, err
	}
	return s.ListApplications(reader)
}

func (s *Service) QueryAccessibleRuns(ctx context.Context, options RunQueryOptions) (RunQueryResult, error) {
	reader, err := s.applicationReadContext(ctx, "pipeline_run.read")
	if err != nil {
		return RunQueryResult{}, err
	}
	result, err := s.QueryRuns(reader, options)
	for i := range result.Runs {
		decorateVisibleApplication(reader, &result.Runs[i].Application)
	}
	return result, err
}

func (s *Service) LatestAccessibleWorkflowRuns(ctx context.Context) ([]model.PipelineRun, error) {
	reader, err := s.applicationReadContext(ctx, "pipeline_run.read")
	if err != nil {
		return nil, err
	}
	runs, err := s.LatestWorkflowRuns(reader)
	for i := range runs {
		decorateVisibleApplication(reader, &runs[i].Application)
	}
	return runs, err
}
