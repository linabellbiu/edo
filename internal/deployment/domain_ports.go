package deployment

import (
	"context"
	"time"

	"edo/internal/cache"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

// CachedDomainPorts 只读已核对应用归属的 Compose Stack 部署快照。
// 返回的服务、容器和端口均为只读。空服务列表与快照不可用须区分处理。
func (s *Service) CachedDomainPorts(ctx context.Context, record *model.DeploymentRecord) ([]dockerengine.ComposeServiceState, bool) {
	if record == nil || record.DeploymentPlanKind != model.DeploymentPlanComposeStack || record.ID == "" || record.ProjectID == "" ||
		record.DepartmentID == "" || record.HostID == "" || record.UpdatedAt.IsZero() || record.RuntimeDeletedAt != nil {
		return nil, false
	}
	key, err := s.runtimeSnapshotKey(ctx, record)
	if err != nil {
		s.logger.DebugContext(ctx, "核对应用域名端口快照范围失败", "deployment_id", record.ID, "err", err)
		return nil, false
	}
	state, status := s.runtimeSnapshots.Get(key, time.Now())
	if status.State != cache.SnapshotOK || state == nil || state.DeploymentID != record.ID {
		return nil, false
	}
	return state.Services, true
}
