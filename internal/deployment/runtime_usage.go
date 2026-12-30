package deployment

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"sort"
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

const (
	DefaultRuntimeUsageMinutes = 15
	fineUsageMinutes           = 60
	usagePointsPerMinute       = int(time.Minute / usageFineStep)
	usageFreshFor              = time.Minute
	usageRetainFor             = 5 * time.Minute
)

var ErrRuntimeUsageMinutes = errors.New("请选择支持的资源用量时间范围")

type RuntimeUsage struct {
	State           string                     `json:"state"`
	IntervalSeconds int                        `json:"interval_seconds"`
	From            time.Time                  `json:"from"`
	To              time.Time                  `json:"to"`
	Samples         []model.RuntimeUsageSample `json:"samples,omitempty"`
	HistoryPartial  bool                       `json:"history_partial,omitempty"`
	HistoryInterval int                        `json:"history_interval_seconds,omitempty"`
	HistoryBefore   *time.Time                 `json:"history_before,omitempty"`
}

func dockerSnapshotState(record *model.DeploymentRecord, input dockerengine.RuntimeState) *RuntimeState {
	state := dockerRuntimeState(record.ID, input)
	state.usageContainers = input.UsageContainerIDs(record.TargetID, record.ID)
	state.usageGeneration = input.UsageGeneration()
	return state
}

type locationReaderKey struct{}

type locationReader struct {
	id, departmentID string
	version          uint64
	superuser        bool
}

func locationIdentity(user *model.User) locationReader {
	if user == nil || !user.IsActive {
		return locationReader{}
	}
	return locationReader{user.ID, user.DepartmentID, user.AuthVersion, user.IsSuperuser}
}

// WithLocationReader 固定本次登录身份，防止身份变化后继续读取实例用量。
func WithLocationReader(ctx context.Context, actor *model.User) context.Context {
	return context.WithValue(ctx, locationReaderKey{}, locationIdentity(actor))
}

// 当前项目的实例用量仍需实时核对基础设施授权。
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
	if state.usageGeneration != "" {
		return key + "\x00docker\x00" + state.usageGeneration
	}
	return key + fmt.Sprintf("\x00%d\x00%x", state.usageEpoch, sha256.Sum256([]byte(strings.Join(state.usageContainers, "\x00"))))
}

func kubernetesUsageKey(record *model.DeploymentRecord, state *kube.RuntimeState) string {
	return strings.Join([]string{record.DepartmentID, record.ProjectID, record.ID, record.RuntimeID, state.ObservationScope,
		record.Namespace, record.WorkloadName, record.KubernetesUID}, "\x00")
}

func (s *Service) collectDockerUsage(ctx context.Context, record *model.DeploymentRecord, key string, state *RuntimeState) bool {
	if len(state.usageContainers) == 0 {
		return false
	}
	request, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	point, err := s.docker.SampleContainerUsage(request, cmp.Or(state.RuntimeID, record.RuntimeID), state.usageContainers)
	if err != nil && ctx.Err() == nil {
		s.logger.DebugContext(ctx, "后台采集实例用量失败", "operation", "deployment_usage_collect", "deployment_id", record.ID, "err", err)
	}
	return s.recordUsage(ctx, dockerUsageKey(key, state), point, key, state)
}

// 同一部署仅有一个采集任务。按原始采样时间去重，重复读取清单不能延长旧样本的时效。
func (s *Service) saveUsage(key string, point model.RuntimeUsageSample, now time.Time) bool {
	points, _ := s.runtimeUsage.Get(key, now)
	return s.appendUsage(key, points, point, now)
}

func (s *Service) appendUsage(key string, points []model.RuntimeUsageSample, point model.RuntimeUsageSample, now time.Time) bool {
	if now.Sub(point.At) > 2*time.Minute || point.At.Sub(now) > time.Minute ||
		point.CPUMillicores < 0 || math.IsNaN(point.CPUMillicores) || math.IsInf(point.CPUMillicores, 0) {
		s.runtimeUsage.Fail(key, now)
		return false
	}
	if len(points) > 0 && !point.At.After(points[len(points)-1].At) {
		return false
	}
	// 只在写入时复制一次，不能覆盖并发读者仍持有的历史切片。
	first := max(0, len(points)+1-fineUsageMinutes*usagePointsPerMinute)
	cutoff := now.Add(-fineUsageMinutes * time.Minute)
	for first < len(points) && points[first].At.Before(cutoff) {
		first++
	}
	next := make([]model.RuntimeUsageSample, len(points)-first+1)
	copy(next, points[first:])
	next[len(next)-1] = point
	s.runtimeUsage.Put(key, next, point.At)
	return true
}

func (s *Service) cachedUsage(key, state string, minutes int, now time.Time) *RuntimeUsage {
	points, status := s.runtimeUsage.Get(key, now)
	usage := &RuntimeUsage{
		State: status.State, IntervalSeconds: 30,
		From: now.Add(-time.Duration(minutes) * time.Minute), To: now,
	}
	if len(points) == 0 {
		return usage
	}
	// 主机时钟可能略快。未来的样本暂不展示，也不能让上一次实测值看起来更新。
	end := len(points)
	for end > 0 && points[end-1].At.After(now) {
		end--
	}
	if end == 0 {
		usage.State = cache.SnapshotPending
		return usage
	}
	age := now.Sub(points[end-1].At)
	if age >= usageRetainFor {
		usage.State = cache.SnapshotUnavailable
		return usage
	}
	if state == cache.SnapshotStale || age >= usageFreshFor {
		usage.State = cache.SnapshotStale
	}
	// 以服务端当前时间裁切，不按点数推算时间。只读视图限制容量，不复制整段历史。
	first := sort.Search(end, func(i int) bool { return !points[i].At.Before(usage.From) })
	first = max(first, end-minutes*usagePointsPerMinute)
	usage.Samples = points[first:end:end]
	return usage
}
