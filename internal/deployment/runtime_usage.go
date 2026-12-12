package deployment

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"edo/internal/access"
	"edo/internal/cache"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/infrastructure"
	"edo/internal/kube"
	"edo/internal/model"
)

type RuntimeUsage struct {
	State           string                     `json:"state"`
	IntervalSeconds int                        `json:"interval_seconds"`
	Samples         []model.RuntimeUsageSample `json:"samples,omitempty"`
}

func dockerSnapshotState(record *model.DeploymentRecord, input dockerengine.RuntimeState) *RuntimeState {
	state := dockerRuntimeState(record.ID, input)
	state.usageContainers = input.UsageContainerIDs(record.TargetID, record.ID)
	return state
}

// 共享项目已在 sharedApplicationLocations 复核访问者与目标。原项目读取也要实时检查独立授权。
func (s *Service) canReadRuntimeUsage(ctx context.Context, record *model.DeploymentRecord) bool {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID != record.ProjectID || scope.UserID == "" {
		return false
	}
	if record.Platform == model.DeploymentKubernetes {
		// 工作负载、Pod 和 metrics 的读取授权由同一次集群查询复核。
		return infrastructure.RequireCluster(s.db, ctx, scope.ProjectID, scope.UserID, record.RuntimeID, record.Namespace, s.logger) == nil
	}
	actor, err := access.FreshPlatformPermissions(s.db, ctx, scope.UserID)
	if err != nil {
		s.logger.DebugContext(ctx, "无法核对实例指标读取权限", "operation", "deployment_usage_permissions", "deployment_id", record.ID, "err", err)
		return false
	}
	if reader, ok := ctx.Value(locationReaderKey{}).(locationReader); ok && reader != locationIdentity(&actor.User) {
		return false
	}
	return actor.Permissions[access.PermissionClusterRead] &&
		infrastructure.RequireHost(s.db, ctx, scope.ProjectID, scope.UserID, record.HostID, s.logger) == nil
}

func dockerUsageKey(key string, state *RuntimeState) string {
	return key + fmt.Sprintf("\x00%d\x00%x", state.usageEpoch, sha256.Sum256([]byte(strings.Join(state.usageContainers, "\x00"))))
}

func kubernetesUsageKey(record *model.DeploymentRecord, state *kube.RuntimeState) string {
	return strings.Join([]string{record.DepartmentID, record.ProjectID, record.ID, record.RuntimeID, state.ObservationScope,
		record.Namespace, record.WorkloadName, record.KubernetesUID}, "\x00")
}

func (s *Service) collectDockerUsage(ctx context.Context, record *model.DeploymentRecord, key string, state *RuntimeState) {
	if len(state.usageContainers) == 0 {
		return
	}
	request, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	point, err := s.docker.SampleContainerUsage(request, cmp.Or(state.RuntimeID, record.RuntimeID), state.usageContainers)
	if err != nil && ctx.Err() == nil {
		s.logger.DebugContext(ctx, "后台采集实例用量失败", "operation", "deployment_usage_collect", "deployment_id", record.ID, "err", err)
	}
	// 统计请求返回时，容器可能已经被停止、重启或替换。
	s.runtimePublishMu.Lock()
	defer s.runtimePublishMu.Unlock()
	now := time.Now().UTC()
	if current, _ := s.runtimeSnapshots.Get(key, now); current == state {
		s.saveUsage(dockerUsageKey(key, state), point, now)
	}
}

// 同一部署仅有一个采集任务。按原始采样时间去重，重复读取清单不能延长旧样本的时效。
func (s *Service) saveUsage(key string, point model.RuntimeUsageSample, now time.Time) {
	if now.Sub(point.At) > 2*time.Minute || point.At.Sub(now) > time.Minute ||
		point.CPUMillicores < 0 || math.IsNaN(point.CPUMillicores) || math.IsInf(point.CPUMillicores, 0) {
		s.runtimeUsage.Fail(key, now)
		return
	}
	points, _ := s.runtimeUsage.Get(key, now)
	if len(points) > 0 && !point.At.After(points[len(points)-1].At) {
		return
	}
	// 仅保留最近 15 分钟，最多 60 个点。读者持有的切片始终不可变。
	first := max(0, len(points)-59)
	for first < len(points) && point.At.Sub(points[first].At) > 15*time.Minute {
		first++
	}
	s.runtimeUsage.Put(key, append(slices.Clone(points[first:]), point), point.At)
}

func (s *Service) cachedUsage(key, state string) *RuntimeUsage {
	points, status := s.runtimeUsage.Get(key, time.Now())
	if state == cache.SnapshotStale && status.State == cache.SnapshotOK {
		status.State = cache.SnapshotStale
	}
	return &RuntimeUsage{State: status.State, IntervalSeconds: 30, Samples: points}
}
