// Package infrastructure 收紧项目部署目标的使用范围，不授予基础设施管理或凭据权限。
package infrastructure

import (
	"context"
	"errors"
	"log/slog"
	"maps"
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
	Independent         bool
	Superuser           bool
	DepartmentID        string
	HostDepartmentID    string
	Hosts               map[string]bool
	AssignedDepartments map[string]string
	Clusters            map[string]model.ProjectInfrastructureClusterGrant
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
// 部门外主机仅按项目显式分配关系使用，管理员也必须核验该关系。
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
	policy.AssignedDepartments = map[string]string{}
	policy.Clusters = map[string]model.ProjectInfrastructureClusterGrant{}
	if projectID == "" {
		return policy, nil
	}
	scope, scoped := database.DepartmentScopeFromContext(ctx)
	if scoped && scope.ProjectID == projectID {
		policy.HostDepartmentID = scope.DepartmentID
	}
	neutral := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, AllDepartments: true})
	query := db.WithContext(neutral)
	// 同一条查询核对项目归属和当前账号，默认项目不沿用旧运行记录中的用户部门。
	var binding struct {
		ProjectDepartment string
		UserDepartment    string
		Active            bool
		Independent       bool
		Superuser         bool
	}
	row := query.Table("projects AS p").
		Select("p.department_id AS project_department, p.is_active AS active, u.department_id AS user_department, u.is_superuser AS superuser, (a.project_id IS NOT NULL) AS independent").
		Joins("LEFT JOIN project_infrastructure_authorizations AS a ON a.project_id = p.uuid").
		Joins("LEFT JOIN users AS u ON u.uuid = ? AND u.is_active = ?", actorID, true).
		Where("p.uuid = ?", projectID).Take(&binding)
	if errors.Is(row.Error, gorm.ErrRecordNotFound) {
		// 尚未绑定项目记录的内部调用仍受已核验的部门范围限制。
		if policy.HostDepartmentID == "" {
			return policy, ErrDenied
		}
		return policy, nil
	}
	if row.Error != nil {
		return policy, row.Error
	}
	if !binding.Active || binding.ProjectDepartment == "" {
		return policy, ErrDenied
	}
	if projectID == database.GlobalDefaultProjectID() {
		if binding.UserDepartment != "" {
			policy.HostDepartmentID = binding.UserDepartment
		} else if scope.AllDepartments || policy.HostDepartmentID == "" && actorID != "" {
			return policy, ErrDenied
		}
	} else {
		policy.HostDepartmentID = binding.ProjectDepartment
	}
	if !binding.Independent {
		return policy, nil
	}
	if actorID == "" || binding.UserDepartment == "" {
		return policy, ErrDenied
	}
	policy.Independent = true
	policy.Superuser = binding.Superuser
	policy.DepartmentID = policy.HostDepartmentID
	if projectID == database.GlobalDefaultProjectID() {
		// 默认项目内的集群沿用已核验的资源部门。
		if scope, ok := database.DepartmentScopeFromContext(ctx); ok && scope.ProjectID == projectID && scope.DepartmentID != "" {
			policy.DepartmentID = scope.DepartmentID
		}
	}
	var hosts []model.ProjectInfrastructureHostGrant
	if err = query.Where("project_id = ?", projectID).
		Where("source_department_id = '' OR source_department_id IN (SELECT uuid FROM departments WHERE is_active = ?)", true).
		Find(&hosts).Error; err != nil {
		return policy, err
	}
	for _, h := range hosts {
		if h.SourceDepartmentID == "" {
			policy.Hosts[h.HostID] = true
		} else if projectID != database.GlobalDefaultProjectID() && h.TargetDepartmentID == policy.HostDepartmentID {
			policy.AssignedDepartments[h.HostID] = h.SourceDepartmentID
		}
	}
	if policy.Superuser {
		return policy, nil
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

// ScopeHosts 只读取本部门和明确添加的主机，随后仍用 AllowsHost 核对当前归属及授权。
func (p UsePolicy) ScopeHosts(q *gorm.DB, departmentID string) *gorm.DB {
	if departmentID != p.HostDepartmentID || len(p.AssignedDepartments) == 0 {
		return q.Where("department_id = ?", departmentID)
	}
	return q.Where("department_id = ? OR uuid IN ?", departmentID, slices.Collect(maps.Keys(p.AssignedDepartments)))
}

func (p UsePolicy) AllowsHost(host model.Host) bool {
	if p.HostDepartmentID != "" && host.DepartmentID != p.HostDepartmentID {
		return p.Independent && host.IsActive && host.DepartmentID != "" && p.AssignedDepartments[host.ID] == host.DepartmentID
	}
	return !p.Independent || p.Superuser || host.IsActive && p.Hosts[host.ID]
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
	if !p.Independent && p.HostDepartmentID == "" {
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
	if !policy.Independent && policy.HostDepartmentID == "" {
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
