package access

import "context"

// NotifyInfrastructureAuthorizationChanged 复用策略版本通知；不注销登录、不变更个人凭据。
func (s *Service) NotifyInfrastructureAuthorizationChanged(ctx context.Context, projectIDs ...string) error {
	return s.syncPolicy("project_infrastructure_authorization")
}
