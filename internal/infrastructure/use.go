// Package infrastructure 收紧项目部署目标的使用范围，不授予基础设施管理或凭据权限。
package infrastructure

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
)

var (
	ErrDenied      = errors.New("项目未获准使用此部署目标，请联系部门管理员")
	ErrUnavailable = errors.New("无法核验项目基础设施授权，请稍后重试")
)

type UsePolicy struct {
	Independent  bool
	Superuser    bool
	DepartmentID string
	Hosts        map[string]bool
	Clusters     map[string]model.ProjectInfrastructureClusterGrant
}

// CanUseForeignTarget 仅用于已有跨归属保护的部署依赖。不能从任务快照或请求中的管理员标记推断权限。
func CanUseForeignTarget(db *gorm.DB, ctx context.Context, projectID string) bool {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID == "" || scope.DepartmentID == "" || projectID == "" || scope.ProjectID != projectID {
		return false
	}
	var user model.User
	result := db.WithContext(neutralContext(ctx, scope.UserID)).Select("uuid").
		Where("uuid = ? AND is_active = ? AND is_superuser = ?", scope.UserID, true, true).Limit(1).Find(&user)
	if result.Error != nil {
		slog.ErrorContext(ctx, "核验跨部门部署权限失败", "operation", "deployment_target_owner", "project_id", projectID, "actor_id", scope.UserID, "err", result.Error)
		return false
	}
	return result.RowsAffected == 1
}

// LoadUsePolicy 每次从数据库读取，不复用页面或运行快照中的旧授权。
// 继承模式由调用处原有部门、身份及操作权限校验决定，保持旧项目运行语义。
func LoadUsePolicy(db *gorm.DB, ctx context.Context, projectID, actorID string, loggers ...*slog.Logger) (policy UsePolicy, err error) {
	defer func() {
		if err != nil {
			diagnosticLogger(loggers).WarnContext(ctx, "读取项目基础设施使用授权失败", "operation", "infrastructure_use_load", "project_id", projectID, "actor_id", actorID, "err", err)
			if !errors.Is(err, ErrDenied) {
				err = ErrUnavailable
			}
		}
	}()
	policy.Hosts = map[string]bool{}
	policy.Clusters = map[string]model.ProjectInfrastructureClusterGrant{}
	if projectID == "" {
		return policy, nil
	}
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, AllDepartments: true})
	query := db.WithContext(neutral)
	var config model.ProjectInfrastructureAuthorization
	err = query.First(&config, "project_id = ?", projectID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	policy.Independent = true
	var project model.Project
	if err = query.First(&project, "uuid = ? AND is_active = ?", projectID, true).Error; err != nil {
		return policy, err
	}
	policy.DepartmentID = project.DepartmentID
	var user model.User
	if actorID == "" {
		return policy, ErrDenied
	}
	if err = query.First(&user, "uuid = ? AND is_active = ?", actorID, true).Error; err != nil {
		return policy, err
	}
	policy.Superuser = user.IsSuperuser
	if policy.Superuser {
		return policy, nil
	}
	if project.IsDefault {
		policy.DepartmentID = user.DepartmentID
		// 已授权的分配应用按原资源部门执行，不能改用访问者部门或默认项目元数据。
		if scope, ok := database.DepartmentScopeFromContext(ctx); ok && scope.ProjectID == projectID && scope.DepartmentID != "" {
			policy.DepartmentID = scope.DepartmentID
		}
	}
	var hosts []model.ProjectInfrastructureHostGrant
	if err = query.Where("project_id = ?", projectID).Find(&hosts).Error; err != nil {
		return policy, err
	}
	for _, h := range hosts {
		policy.Hosts[h.HostID] = true
	}
	var clusters []model.ProjectInfrastructureClusterGrant
	if err = query.Where("project_id = ?", projectID).Find(&clusters).Error; err != nil {
		return policy, err
	}
	for _, c := range clusters {
		policy.Clusters[c.ClusterID] = c
	}
	return policy, nil
}
func (p UsePolicy) AllowsHost(host model.Host) bool {
	return !p.Independent || p.Superuser || host.IsActive && host.DepartmentID == p.DepartmentID && p.Hosts[host.ID]
}

// AllowsCluster 仅判定部署命名空间，不将空值当作全部或集群级权限。
func (p UsePolicy) AllowsCluster(cluster model.KubernetesCluster, namespace string) bool {
	if !p.Independent || p.Superuser {
		return true
	}
	grant, ok := p.Clusters[cluster.ID]
	return ok && cluster.IsActive && cluster.DepartmentID == p.DepartmentID && namespace != "" && (grant.AllNamespaces || slices.Contains(grant.Namespaces, namespace))
}
func RequireHost(db *gorm.DB, ctx context.Context, projectID, actorID, hostID string, loggers ...*slog.Logger) error {
	p, err := LoadUsePolicy(db, ctx, projectID, actorID, loggers...)
	if err != nil {
		return err
	}
	if !p.Independent || p.Superuser {
		return nil
	}
	var host model.Host
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, AllDepartments: true})
	if err = db.WithContext(neutral).First(&host, "uuid = ?", hostID).Error; err != nil {
		return useFailure(ctx, projectID, hostID, err, loggers...)
	}
	if !p.AllowsHost(host) {
		return useFailure(ctx, projectID, hostID, ErrDenied, loggers...)
	}
	return nil
}
func RequireCluster(db *gorm.DB, ctx context.Context, projectID, actorID, clusterID, namespace string, loggers ...*slog.Logger) error {
	p, err := LoadUsePolicy(db, ctx, projectID, actorID, loggers...)
	if err != nil {
		return err
	}
	if !p.Independent || p.Superuser {
		return nil
	}
	var cluster model.KubernetesCluster
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, AllDepartments: true})
	if err = db.WithContext(neutral).First(&cluster, "uuid = ?", clusterID).Error; err != nil {
		return useFailure(ctx, projectID, clusterID, err, loggers...)
	}
	if namespace == "" || !p.AllowsCluster(cluster, namespace) {
		return useFailure(ctx, projectID, clusterID, ErrDenied, loggers...)
	}
	return nil
}
func RequireTarget(db *gorm.DB, ctx context.Context, target model.DeploymentTarget, actorID string, loggers ...*slog.Logger) error {
	projectID := target.ProjectID
	if projectID == "" {
		scope, _ := database.DepartmentScopeFromContext(ctx)
		projectID = scope.ProjectID
	}
	if target.Platform == model.DeploymentKubernetes {
		return RequireCluster(db, ctx, projectID, actorID, target.RuntimeID, target.Namespace, loggers...)
	}
	policy, err := LoadUsePolicy(db, ctx, projectID, actorID, loggers...)
	if err != nil {
		return err
	}
	if !policy.Independent || policy.Superuser {
		return nil
	}
	ids := target.HostIDs
	if ids == nil {
		ids = []string{target.HostID}
	}
	unique := map[string]bool{}
	for _, id := range ids {
		if id == "" {
			return useFailure(ctx, projectID, id, ErrDenied, loggers...)
		}
		unique[id] = true
	}
	if len(unique) == 0 {
		return useFailure(ctx, projectID, "", ErrDenied, loggers...)
	}
	var hosts []model.Host
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, AllDepartments: true})
	if err = db.WithContext(neutral).Select("uuid", "department_id", "is_active").Where("uuid IN ?", ids).Find(&hosts).Error; err != nil {
		return useFailure(ctx, projectID, "", err, loggers...)
	}
	if len(hosts) != len(unique) {
		return useFailure(ctx, projectID, "", ErrDenied, loggers...)
	}
	for _, host := range hosts {
		if !policy.AllowsHost(host) {
			return useFailure(ctx, projectID, host.ID, ErrDenied, loggers...)
		}
	}
	return nil
}
func useFailure(ctx context.Context, projectID, resourceID string, err error, loggers ...*slog.Logger) error {
	diagnosticLogger(loggers).WarnContext(ctx, "项目部署目标使用授权核验失败", "operation", "infrastructure_use", "project_id", projectID, "resource_id", resourceID, "err", err)
	if errors.Is(err, ErrDenied) || errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrDenied
	}
	return ErrUnavailable
}

func diagnosticLogger(loggers []*slog.Logger) *slog.Logger {
	if len(loggers) > 0 && loggers[0] != nil {
		return loggers[0]
	}
	return slog.Default()
}
