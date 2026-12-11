package access

import "context"

// NotifyInfrastructureAuthorizationChanged 复用策略版本通知；不注销登录、不变更个人凭据。
// 跨项目分配应用的执行者也可能受原项目授权变化影响，因此使用策略广播。
func (s *Service) NotifyInfrastructureAuthorizationChanged(ctx context.Context, projectID string) error {
	return s.syncPolicy("project_infrastructure_authorization")
}
