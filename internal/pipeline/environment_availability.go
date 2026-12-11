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
	if err := infrastructure.RequireTarget(queryDB, ctx, target, scope.UserID, s.logger); err != nil {
		return false, err
	}
	if target.DepartmentID == "" {
		return false, nil
	}
	if target.Platform == model.DeploymentKubernetes {
		var cluster model.KubernetesCluster
		err := queryDB.WithContext(ctx).First(&cluster, "uuid = ? AND department_id = ? AND is_active = ?", target.RuntimeID, target.DepartmentID, true).Error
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
	var hosts []model.Host
	if err := queryDB.WithContext(ctx).Where("uuid IN ? AND department_id = ? AND is_active = ?", hostIDs, target.DepartmentID, true).Find(&hosts).Error; err != nil {
		if s.logger != nil {
			s.logger.ErrorContext(ctx, "校验执行主机失败", "operation", operation, "deployment_target_id", target.ID, "host_ids", hostIDs, "project_id", target.ProjectID, "department_id", target.DepartmentID, "err", err)
		}
		return false, errDeploymentEnvironmentCheckFailed
	}
	return len(hosts) == len(selected), nil
}
