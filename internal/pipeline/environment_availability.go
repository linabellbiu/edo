package pipeline

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/infrastructure"
	"edo/internal/model"
)

var errDeploymentEnvironmentCheckFailed = errors.New("校验执行主机失败，请稍后重试")
var errDeploymentClusterCheckFailed = errors.New("校验 Kubernetes 集群失败，请稍后重试")

// 只检查已固定的执行目标；主机组用于组织候选项，不再作为部署的环境门槛。
// 基础设施按部门共享，业务方案和运行的项目权限仍由调用边界校验。
func (s *Service) deploymentEnvironmentAvailable(
	ctx context.Context,
	queryDB *gorm.DB,
	target model.DeploymentTarget,
	operation string,
) (bool, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if target.DepartmentID == "" || scope.ProjectID != "" && target.ProjectID != scope.ProjectID || scope.DepartmentID != "" && scope.DepartmentID != target.DepartmentID {
		return false, nil
	}
	query := queryDB.WithContext(database.WithDeploymentInfrastructure(ctx))
	if target.Platform == model.DeploymentKubernetes {
		if err := infrastructure.RequireTarget(queryDB, ctx, target, scope.UserID, s.logger); err != nil {
			return false, err
		}
		query = query.Where("uuid = ?", target.RuntimeID)
		if scope.UserID == "" || scope.ProjectID == "" || scope.DepartmentID == "" {
			query = query.Where("department_id = ?", target.DepartmentID)
		}
		var cluster model.KubernetesCluster
		err := query.Where("is_active = ?", true).First(&cluster).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			if s.logger != nil {
				s.logger.ErrorContext(ctx, "校验 Kubernetes 集群失败", "operation", operation, "deployment_target_id", target.ID, "cluster_id", target.RuntimeID, "project_id", target.ProjectID, "department_id", target.DepartmentID, "err", err)
			}
			return false, errDeploymentClusterCheckFailed
		}
		return true, nil
	}
	hostIDs := target.HostIDs
	if hostIDs == nil && target.HostID != "" {
		hostIDs = []string{target.HostID}
	}
	if len(hostIDs) == 0 || len(hostIDs) > 100 {
		return false, nil
	}
	selected := make(map[string]bool, len(hostIDs))
	for _, id := range hostIDs {
		if id == "" || selected[id] {
			return false, nil
		}
		selected[id] = true
	}
	policy, err := infrastructure.LoadUsePolicy(queryDB, ctx, target.ProjectID, scope.UserID, s.logger)
	if err != nil {
		return false, err
	}
	// 一次批量读取同时检查部门、启用状态和项目使用授权。
	var hosts []model.Host
	query = policy.ScopeHosts(query.Where("uuid IN ?", hostIDs), target.DepartmentID)
	if err := query.Select("uuid", "department_id", "is_active").Where("is_active = ?", true).Find(&hosts).Error; err != nil {
		if s.logger != nil {
			s.logger.ErrorContext(ctx, "校验执行主机失败", "operation", operation, "deployment_target_id", target.ID, "host_ids", hostIDs, "project_id", target.ProjectID, "department_id", target.DepartmentID, "err", err)
		}
		return false, errDeploymentEnvironmentCheckFailed
	}
	for _, host := range hosts {
		if !policy.AllowsHost(host) {
			if s.logger != nil {
				s.logger.WarnContext(ctx, "执行主机不在项目授权范围", "operation", operation, "deployment_target_id", target.ID, "host_id", host.ID, "project_id", target.ProjectID, "err", infrastructure.ErrDenied)
			}
			return false, infrastructure.ErrDenied
		}
	}
	return len(hosts) == len(selected), nil
}
