package pipeline

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
)

// ApplicationResourceAccess 只在当前项目解析准确资源编号，不能由分配关系切换发布资源范围。
type ApplicationResourceAccess struct {
	ApplicationID, OwnerProjectID, OwnerDepartmentID, RepositoryID string
	AccessProjectID                                                string
	Superuser                                                      bool
	userID                                                         string
	authVersion                                                    uint64
}

func (a ApplicationResourceAccess) DataContext(ctx context.Context) context.Context {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || !a.Superuser || scope.ProjectID != a.OwnerProjectID || scope.UserID != a.userID {
		return ctx
	}
	scope.DepartmentID, scope.AllDepartments = a.OwnerDepartmentID, false
	data := database.WithDepartmentScope(ctx, scope)
	return context.WithValue(database.WithDeploymentInfrastructure(data), applicationSuperuserKey{}, a)
}

type applicationSuperuserKey struct{}

// 超管在同一项目内按资源的实际部门访问，写入和持续读取仍复核当前数据库身份。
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

// 凭资源编号访问时始终保留项目过滤。归档应用的运行、制品可在原项目继续查阅。
func (s *Service) resolveProjectResource(ctx context.Context, resource ApplicationResourceAccess, missing error) (ApplicationResourceAccess, error) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || resource.OwnerProjectID != scope.ProjectID {
		return ApplicationResourceAccess{}, missing
	}
	resource.AccessProjectID = scope.ProjectID
	if scope.AllDepartments || resource.OwnerDepartmentID != scope.DepartmentID {
		current, err := access.FreshProjectPermissions(s.db, ctx, scope.UserID, scope.ProjectID)
		if err != nil {
			return ApplicationResourceAccess{}, err
		}
		if !current.User.IsSuperuser {
			return ApplicationResourceAccess{}, missing
		}
		resource.Superuser, resource.userID, resource.authVersion = true, current.User.ID, current.User.AuthVersion
		return resource, nil
	}
	allowed, err := s.ownerApplicationAssociated(ctx, resource.ApplicationID)
	if err != nil {
		return ApplicationResourceAccess{}, err
	}
	if !allowed {
		return ApplicationResourceAccess{}, missing
	}
	return resource, nil
}

func (s *Service) ResolveApplicationResourceAccess(ctx context.Context, applicationID string) (ApplicationResourceAccess, error) {
	if _, err := s.deliveryScope(ctx); err != nil {
		return ApplicationResourceAccess{}, ErrApplicationNotFound
	}
	var app model.Application
	if err := s.db.WithContext(database.WithoutProjectResourceVisibility(ctx)).Select("uuid", "project_id", "department_id", "repository_id").First(&app, "uuid = ?", applicationID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ApplicationResourceAccess{}, ErrApplicationNotFound
		}
		return ApplicationResourceAccess{}, err
	}
	return s.resolveProjectResource(ctx, ApplicationResourceAccess{ApplicationID: app.ID, OwnerProjectID: app.ProjectID, OwnerDepartmentID: app.DepartmentID, RepositoryID: app.RepositoryID}, ErrApplicationNotFound)
}

func (s *Service) ResolveRunResourceAccess(ctx context.Context, runID string) (ApplicationResourceAccess, error) {
	if _, err := s.deliveryScope(ctx); err != nil {
		return ApplicationResourceAccess{}, ErrPipelineRunNotFound
	}
	var run model.PipelineRun
	if err := s.db.WithContext(ctx).Select("application_id", "project_id", "department_id").First(&run, "uuid = ?", runID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ApplicationResourceAccess{}, ErrPipelineRunNotFound
		}
		return ApplicationResourceAccess{}, err
	}
	return s.resolveProjectResource(ctx, ApplicationResourceAccess{ApplicationID: run.ApplicationID, OwnerProjectID: run.ProjectID, OwnerDepartmentID: run.DepartmentID}, ErrPipelineRunNotFound)
}

func (s *Service) ResolveArtifactResourceAccess(ctx context.Context, artifactID string) (ApplicationResourceAccess, error) {
	if _, err := s.deliveryScope(ctx); err != nil {
		return ApplicationResourceAccess{}, ErrApplicationNotFound
	}
	var item model.Artifact
	if err := s.db.WithContext(ctx).Select("application_id", "project_id", "department_id").First(&item, "uuid = ?", artifactID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ApplicationResourceAccess{}, ErrApplicationNotFound
		}
		return ApplicationResourceAccess{}, err
	}
	return s.resolveProjectResource(ctx, ApplicationResourceAccess{ApplicationID: item.ApplicationID, OwnerProjectID: item.ProjectID, OwnerDepartmentID: item.DepartmentID}, ErrApplicationNotFound)
}

func (s *Service) CheckApplicationResourceAccess(ctx context.Context, resource ApplicationResourceAccess, permission string) bool {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || resource.OwnerProjectID != scope.ProjectID || resource.AccessProjectID != scope.ProjectID {
		return false
	}
	if resource.Superuser {
		if scope.UserID != resource.userID {
			return false
		}
		err := authorizeApplicationSuperuser(resource.DataContext(ctx), s.db, resource.ApplicationID, permission)
		if err != nil {
			s.logger.WarnContext(ctx, "超管应用权限复核失败", "operation", "application_superuser_access", "application_id", resource.ApplicationID, "access_project_id", resource.AccessProjectID, "err", err)
		}
		return err == nil
	}
	if resource.OwnerDepartmentID != scope.DepartmentID {
		return false
	}
	allowed, err := s.ownerApplicationAssociated(ctx, resource.ApplicationID)
	if err != nil {
		s.logger.WarnContext(ctx, "复核应用项目关联失败", "operation", "application_owner_association", "application_id", resource.ApplicationID, "project_id", resource.AccessProjectID, "err", err)
	}
	return err == nil && allowed
}

type applicationVisibilityKey struct{}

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
	scope.AllDepartments = current.User.IsSuperuser && scope.ProjectID == database.GlobalDefaultProjectID()
	ctx = context.WithValue(ctx, applicationVisibilityKey{}, scope)
	return database.WithDepartmentScope(ctx, scope), nil
}

// 应用依赖、运行和概览均保留数据库项目过滤。分配只补充应用列表中的基本信息。
func visibleApplicationRows(ctx context.Context, query *gorm.DB, applicationColumn string) *gorm.DB {
	scope, enabled := ctx.Value(applicationVisibilityKey{}).(database.DepartmentScope)
	if !enabled {
		return query
	}
	return query.Where("NOT EXISTS (SELECT 1 FROM project_resource_exclusions removed WHERE removed.project_id = ? AND removed.resource_kind = 'application' AND removed.resource_id = "+applicationColumn+" AND removed.is_removed = ?)", scope.ProjectID, true)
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
	scope, enabled := ctx.Value(applicationVisibilityKey{}).(database.DepartmentScope)
	if !enabled || app == nil {
		return
	}
	app.OwnerProjectID, app.AccessProjectID = app.ProjectID, scope.ProjectID
	app.IsShared = app.ProjectID != scope.ProjectID
}

func (s *Service) ListAccessibleApplications(ctx context.Context, ids ...string) ([]model.Application, error) {
	reader, err := s.applicationReadContext(ctx, "application.read")
	if err != nil {
		return nil, err
	}
	apps, err := s.ListApplications(reader, ids...)
	if err != nil {
		return nil, err
	}
	// 单独投影明确分配给本项目的应用，禁止预加载来源仓库、流水线及其配置。
	scope, _ := database.DepartmentScopeFromContext(reader)
	lookup := database.WithDepartmentScope(reader, database.DepartmentScope{UserID: scope.UserID, AllDepartments: true})
	var assigned []model.Application
	query := s.db.WithContext(lookup).Model(&model.Application{})
	if len(ids) > 0 {
		query = query.Where("applications.uuid IN ?", ids)
	}
	err = query.
		Select("applications.uuid", "applications.name", "applications.description", "applications.is_active", "applications.project_id").
		Joins("JOIN application_project_assignments a ON a.application_id = applications.uuid AND a.target_project_id = ?", scope.ProjectID).
		Joins("JOIN projects source ON source.uuid = applications.project_id AND source.is_active = TRUE AND (source.department_id = applications.department_id OR source.is_default = TRUE)").
		Joins("JOIN projects target ON target.uuid = a.target_project_id AND target.is_active = TRUE").
		Where("applications.project_id <> ? AND (target.department_id = ? OR target.is_default = TRUE)", scope.ProjectID, scope.DepartmentID).
		Where("target.is_default = FALSE OR applications.department_id = ? OR ?", scope.DepartmentID, scope.AllDepartments).
		Find(&assigned).Error
	if err != nil {
		s.logger.ErrorContext(ctx, "读取项目分配的应用失败", "operation", "assigned_application_list", "project_id", scope.ProjectID, "err", err)
		return nil, errors.New("读取分配的应用失败")
	}
	if len(assigned) == 0 {
		return apps, nil
	}
	for i := range assigned {
		assigned[i].Workflows = []model.ReleaseWorkflow{}
		decorateVisibleApplication(reader, &assigned[i])
	}
	apps = append(apps, assigned...)
	slices.SortFunc(apps, func(a, b model.Application) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return apps, nil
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

func (s *Service) LatestAccessibleWorkflowRuns(ctx context.Context, applicationIDs ...string) ([]model.PipelineRun, error) {
	reader, err := s.applicationReadContext(ctx, "pipeline_run.read")
	if err != nil {
		return nil, err
	}
	runs, err := s.LatestWorkflowRuns(reader, applicationIDs...)
	for i := range runs {
		decorateVisibleApplication(reader, &runs[i].Application)
	}
	return runs, err
}
