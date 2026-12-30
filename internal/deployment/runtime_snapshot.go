package deployment

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"edo/internal/cache"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/infrastructure"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/monitoringrange"
	"gorm.io/gorm"
)

// CachedRuntimeState 只读取后台展示快照，运行操作的预检仍核对实际实例。
func (s *Service) CachedRuntimeState(ctx context.Context, id string) (*RuntimeState, cache.SnapshotStatus, error) {
	return s.CachedRuntimeStateForUsage(ctx, id, DefaultRuntimeUsageMinutes)
}

// CachedRuntimeStateForUsage 只改变返回的用量时间范围，仅允许读取当前项目的部署记录。
func (s *Service) CachedRuntimeStateForUsage(ctx context.Context, id string, minutes int) (*RuntimeState, cache.SnapshotStatus, error) {
	if minutes < 1 || minutes > 7*24*60 || !monitoringrange.Valid(minutes*60) {
		s.logger.WarnContext(ctx, "运行实例用量时间范围无效", "operation", "deployment_runtime_usage_range", "deployment_id", id, "err", ErrRuntimeUsageMinutes)
		return nil, cache.SnapshotStatus{}, ErrRuntimeUsageMinutes
	}
	if err := s.requireReadScope(ctx, "deployment_runtime_snapshot"); err != nil {
		return nil, cache.SnapshotStatus{}, ErrDeploymentNotFound
	}
	id = strings.TrimSpace(id)
	record, err := s.currentDeployment(ctx, id)
	if err != nil {
		return nil, cache.SnapshotStatus{}, err
	}
	if record.Platform == model.DeploymentKubernetes && s.kube != nil {
		state, stamp, err := s.kube.CachedDeploymentState(ctx, record.RuntimeID, record.Namespace, record.WorkloadName, record.KubernetesUID)
		if err != nil || state == nil {
			return nil, stamp, err
		}
		view := kubernetesRuntimeState(id, *state)
		if state.UsageReadable && s.canReadRuntimeUsage(ctx, record) {
			view.Usage = s.runtimeUsageWindow(ctx, kubernetesUsageKey(record, state), stamp.State, minutes, time.Now().UTC())
		}
		return view, stamp, nil
	}
	key, err := s.runtimeSnapshotKey(ctx, record)
	if err != nil {
		s.logger.DebugContext(ctx, "无法确认运行实例缓存范围", "operation", "deployment_runtime_snapshot_scope", "deployment_id", id, "err", err)
		return nil, cache.SnapshotStatus{State: cache.SnapshotUnavailable}, nil
	}
	state, status := s.runtimeSnapshots.Get(key, time.Now())
	if state != nil && len(state.usageContainers) > 0 && s.canReadRuntimeUsage(ctx, record) {
		view := *state
		view.Usage = s.runtimeUsageWindow(ctx, dockerUsageKey(key, state), status.State, minutes, time.Now().UTC())
		return &view, status, nil
	}
	return state, status, nil
}

func (s *Service) RunRuntimeSnapshotSync(ctx context.Context) error {
	return cache.RunSnapshotWorkers(ctx, 15*time.Second, "deployment_runtime_snapshots", 8, func(ctx context.Context, yield func(string, model.DeploymentRecord) bool) error {
		// 同一项目内只采集当前成功实例，旧记录的应用从运行记录解析。
		current := s.db.WithContext(ctx).Table("deployment_records AS d").
			Select("MAX(d.id)").Joins("LEFT JOIN pipeline_runs AS r ON r.uuid = d.pipeline_run_id AND r.project_id = d.project_id AND r.department_id = d.department_id").
			Where("d.status = ? AND d.pipeline_run_id <> '' AND d.deployment_plan_id <> '' AND COALESCE(NULLIF(d.application_id, ''), r.application_id, '') <> ''", model.DeploymentSucceeded).
			Where("EXISTS (SELECT 1 FROM projects WHERE projects.uuid = d.project_id AND (projects.department_id = d.department_id OR projects.is_default = TRUE) AND projects.is_active = ?)", true).
			Group("d.department_id, d.project_id, d.deployment_plan_id, d.target_id, COALESCE(NULLIF(d.application_id, ''), r.application_id, '')")
		for cursor := uint64(0); ctx.Err() == nil; {
			var records []model.DeploymentRecord
			err := s.db.WithContext(ctx).Where("id IN (?) AND id > ? AND runtime_deleted_at IS NULL", current, cursor).
				Order("id").Limit(100).Find(&records).Error
			if err != nil {
				return err
			}
			for _, record := range records {
				if !yield(record.ID, record) {
					return nil
				}
				cursor = record.RowID
			}
			if len(records) < 100 {
				return nil
			}
		}
		return nil
	}, func(ctx context.Context, record model.DeploymentRecord) {
		request, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		request = database.WithDepartmentScope(request, database.DepartmentScope{ProjectID: record.ProjectID, DepartmentID: record.DepartmentID})
		if record.ApplicationID == "" {
			var run model.PipelineRun
			if err := s.db.WithContext(request).Select("application_id").First(&run, "uuid = ?", record.PipelineRunID).Error; err != nil {
				s.logger.WarnContext(request, "无法解析旧部署实例的应用", "operation", "deployment_runtime_snapshot_application", "deployment_id", record.ID, "err", err)
				return
			}
			record.ApplicationID = run.ApplicationID
		}
		if err := s.checkConfiguredLocation(request, &record); err != nil {
			if !errors.Is(err, ErrDeploymentNotCurrent) && request.Err() == nil {
				s.logger.WarnContext(request, "无法确认实例的当前部署位置", "operation", "deployment_snapshot_location", "deployment_id", record.ID, "err", err)
			}
			return
		}
		request = s.runtimeCollectionContext(request, &record)
		if record.Platform == model.DeploymentKubernetes {
			s.saveKubernetesObservation(request, &record)
			return
		}
		key, err := s.runtimeSnapshotKey(request, &record)
		if err != nil || !s.runtimeSnapshots.Due(key, time.Now(), 30*time.Second, 15*time.Second) {
			return
		}
		before, stamp := s.runtimeSnapshots.Get(key, time.Now())
		state, err := s.readRuntimeState(request, &record)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.logger.WarnContext(request, "后台采集部署实例状态失败", "operation", "deployment_runtime_snapshot_collect", "deployment_id", record.ID, "err", err)
			state = nil
		} else if state != nil && (state.Kind == "docker" || len(state.Services) > 0) {
			endpoint := state.RuntimeID
			if endpoint == "" {
				endpoint = record.RuntimeID
			}
			// 仅在后台合并同一连接的当前快照，不因展示架构再次请求远端 Docker。
			snapshot, snapshotErr := s.docker.ContainerListSnapshot(database.WithDeploymentInfrastructure(request), endpoint, true)
			if snapshotErr != nil {
				s.logger.DebugContext(request, "读取实例架构快照失败", "operation", "deployment_platform_snapshot", "deployment_id", record.ID, "err", snapshotErr)
			} else if snapshot.Snapshot.State == cache.SnapshotOK {
				applyContainerPlatforms(state, snapshot.Containers)
			}
		}
		if now, published := s.publishRuntimeSample(key, before, state); published {
			s.saveObservation(request, &record, key, state, now)
			sampled := s.collectDockerUsage(request, &record, key, state)
			if sampled || stamp.State != cache.SnapshotOK || !reflect.DeepEqual(before, state) {
				s.realtime.Changed(request, "deployment_runtime", record.ID)
			}
		} else if _, after := s.runtimeSnapshots.Get(key, time.Now()); stamp.State != after.State {
			s.realtime.Changed(request, "deployment_runtime", record.ID)
		}
	})
}

func applyContainerPlatforms(state *RuntimeState, items []dockerengine.Container) {
	// 容器重建后同名实例不再共用架构。多服务分别匹配，不能把首个服务当成整组架构。
	byID := make(map[string]*dockerengine.Container, len(items))
	for i := range items {
		if items[i].ID != "" {
			byID[items[i].ID] = &items[i]
		}
	}
	merge := func(platform *dockerengine.ContainerPlatform, id, imageID string) {
		c := byID[id]
		if c == nil || imageID != "" && c.ImageID != imageID {
			return
		}
		if platform.ImageArchitecture == "" {
			platform.ImageArchitecture = c.ImageArchitecture
		}
		platform.HostArchitecture = c.HostArchitecture
	}
	if state.Kind == "docker" {
		merge(&state.ContainerPlatform, state.ResourceID, "")
	}
	for _, service := range state.Services {
		for i := range service.Containers {
			c := &service.Containers[i]
			merge(&c.ContainerPlatform, c.ID, c.ImageID)
		}
	}
}

// 操作前固定展示范围，避免把旧主机的回执写入变更后的连接。快照不可用不影响原操作的权限与校验。
func (s *Service) controlSnapshotKey(ctx context.Context, record *model.DeploymentRecord) string {
	if isShellRuntime(record) || record.Platform != model.DeploymentDocker && record.DeploymentPlanKind != model.DeploymentPlanComposeStack {
		return ""
	}
	key, err := s.runtimeSnapshotKey(ctx, record)
	if err != nil {
		s.logger.WarnContext(ctx, "无法确认容器操作回执的缓存范围", "operation", "deployment_control_snapshot_scope", "deployment_id", record.ID, "err", err)
		return ""
	}
	return key
}

// 只发布运行时已复核过的真实回执。即使重启沿用同一容器 ID，也必须等待新的用量样本。
func (s *Service) saveControlSnapshot(ctx context.Context, record *model.DeploymentRecord, key string, state *RuntimeState) {
	if key == "" || state == nil {
		return
	}
	view := *state
	// 控制回执还未经过下一轮 inspect 核实，不能从持久历史恢复操作前的用量。
	view.usageGeneration = ""
	s.runtimePublishMu.Lock()
	now := time.Now().UTC()
	view.usageEpoch = now.UnixNano()
	s.runtimeSnapshots.Put(key, &view, now)
	s.runtimePublishMu.Unlock()
	s.saveObservation(ctx, record, key, &view, now)
	s.realtime.Changed(ctx, "deployment_runtime", record.ID)
}

// 并发操作使用同一份不可变快照作版本标识。网络采集和数据库写入均在锁外执行。
func (s *Service) publishRuntimeSample(key string, before, next *RuntimeState) (time.Time, bool) {
	s.runtimePublishMu.Lock()
	defer s.runtimePublishMu.Unlock()
	now := time.Now().UTC()
	if current, _ := s.runtimeSnapshots.Get(key, now); current != before {
		return now, false
	}
	if next == nil {
		s.runtimeSnapshots.Fail(key, now)
		return now, false
	}
	if before != nil && slices.Equal(before.usageContainers, next.usageContainers) && before.usageGeneration == next.usageGeneration {
		next.usageEpoch = before.usageEpoch
	} else {
		next.usageEpoch = now.UnixNano()
	}
	s.runtimeSnapshots.Put(key, next, now)
	return now, true
}

// 仅后台采集可沿用该发布的授权人。页面读取始终独立使用当前访问者，不能借用发布人的权限。
func (s *Service) runtimeCollectionContext(ctx context.Context, record *model.DeploymentRecord) context.Context {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID != "" || scope.ProjectID != record.ProjectID || scope.DepartmentID != record.DepartmentID {
		return ctx
	}
	scope.UserID = record.RequestedBy
	if scope.UserID == "system" {
		actor, err := s.executionAuthority(ctx, record)
		if err != nil {
			return ctx
		}
		scope.UserID = actor
	}
	return database.WithDeploymentInfrastructure(database.WithDepartmentScope(ctx, scope))
}

// 只从已有集群后台缓存留存状态，并以发布时的 UID 识别工作负载。
func (s *Service) saveKubernetesObservation(ctx context.Context, record *model.DeploymentRecord) {
	if s.kube == nil || record.KubernetesUID == "" {
		return
	}
	ctx = kube.WithInternalClusterAccess(ctx, "resource-inventory")
	state, status, err := s.kube.CachedDeploymentState(ctx, record.RuntimeID, record.Namespace, record.WorkloadName, record.KubernetesUID)
	if err != nil {
		s.logger.DebugContext(ctx, "工作负载历史状态暂不可用", "operation", "deployment_observation_collect", "deployment_id", record.ID, "err", err)
		return
	}
	if state != nil && status.CollectedAt != nil {
		view := kubernetesRuntimeState(record.ID, *state)
		s.saveObservation(ctx, record, state.ObservationScope, view, *status.CollectedAt)
		changed := record.ObservedAt == nil || view.State != record.ObservedState || view.Running != record.ObservedRunning
		if state.Replicas > 0 && !state.UsagePending {
			changed = s.recordUsage(ctx, kubernetesUsageKey(record, state), state.UsageSample, "", nil) || changed
		}
		if changed {
			s.realtime.Changed(ctx, "deployment_runtime", record.ID)
		}
	}
}

func (s *Service) saveObservation(ctx context.Context, record *model.DeploymentRecord, key string, state *RuntimeState, at time.Time) {
	if record.ObservedAt != nil && !record.ObservedAt.Before(at) {
		return
	}
	// 更新观察记录不能改变发布的 updated_at，也不能让迟到的采样覆盖较新结果。
	err := s.db.WithContext(ctx).Model(&model.DeploymentRecord{}).
		Where("uuid = ? AND updated_at = ? AND runtime_deleted_at IS NULL AND (observed_at IS NULL OR observed_at < ?)", record.ID, record.UpdatedAt, at).
		UpdateColumns(map[string]any{"observed_at": at, "observed_scope": fmt.Sprintf("%x", sha256.Sum256([]byte(key))), "observed_state": state.State, "observed_running": state.Running}).Error
	if err != nil {
		s.logger.WarnContext(ctx, "留存部署运行状态失败", "operation", "deployment_observation_save", "deployment_id", record.ID, "err", err)
	}
}

type LocationObservation struct {
	CollectedAt *time.Time `json:"collected_at"`
	State       string     `json:"state,omitempty"`
	Running     bool       `json:"running"`
}

// LocationObservation 只返回成功采集并持久化的最小历史摘要，不启动运行检查。
func (s *Service) LocationObservation(ctx context.Context, id string) (LocationObservation, error) {
	if err := s.requireReadScope(ctx, "deployment_location_observation"); err != nil {
		return LocationObservation{}, ErrDeploymentNotFound
	}
	var record model.DeploymentRecord
	if err := s.db.WithContext(ctx).Where("uuid = ? AND status = ? AND pipeline_run_id <> '' AND deployment_plan_id <> ''", id, model.DeploymentSucceeded).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return LocationObservation{}, ErrDeploymentNotFound
		}
		return LocationObservation{}, err
	}
	if record.ObservedAt == nil {
		return LocationObservation{}, nil
	}
	var key string
	var err error
	if record.Platform == model.DeploymentKubernetes {
		if s.kube == nil || record.KubernetesUID == "" {
			return LocationObservation{}, nil
		}
		key, err = s.kube.DeploymentObservationScope(ctx, record.RuntimeID, record.Namespace, record.WorkloadName)
	} else {
		key, err = s.runtimeSnapshotKey(ctx, &record)
	}
	if err != nil {
		return LocationObservation{}, err
	}
	if record.ObservedScope != fmt.Sprintf("%x", sha256.Sum256([]byte(key))) {
		return LocationObservation{}, nil
	}
	return LocationObservation{CollectedAt: record.ObservedAt, State: record.ObservedState, Running: record.ObservedRunning}, nil
}

// 运行快照仍绑定发布项目，调用方不能从主机的其他项目读取实例。
func (s *Service) runtimeHostAllowed(ctx context.Context, record *model.DeploymentRecord, host *model.Host) bool {
	if !host.IsActive {
		return false
	}
	if host.DepartmentID == record.DepartmentID && (host.ProjectID == record.ProjectID || infrastructure.CanUseForeignTarget(s.db, ctx, record.ProjectID)) {
		return true
	}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.UserID == "" || scope.ProjectID != record.ProjectID || scope.DepartmentID != record.DepartmentID {
		return false
	}
	policy, err := infrastructure.LoadUsePolicy(s.db, ctx, record.ProjectID, scope.UserID, s.logger)
	return err == nil && policy.Independent && policy.HostDepartmentID == record.DepartmentID && policy.AllowsHost(*host) &&
		(policy.Hosts[host.ID] || policy.AssignedDepartments[host.ID] != "")
}

func (s *Service) runtimeSnapshotKey(ctx context.Context, record *model.DeploymentRecord) (string, error) {
	ctx = database.WithDeploymentInfrastructure(ctx)
	fields := []string{record.ProjectID, record.DepartmentID, record.ID, record.UpdatedAt.UTC().Format(time.RFC3339Nano)}
	projectID, departmentID := record.ProjectID, record.DepartmentID
	endpointID := record.RuntimeID
	if record.HostID != "" {
		var host model.Host
		if err := s.db.WithContext(ctx).Select("uuid", "project_id", "department_id", "is_active", "updated_at").First(&host, "uuid = ?", record.HostID).Error; err != nil {
			return "", err
		}
		if !s.runtimeHostAllowed(ctx, record, &host) {
			return "", ErrRuntimeStateUnavailable
		}
		projectID, departmentID = host.ProjectID, host.DepartmentID
		fields = append(fields, host.ID, projectID, departmentID, host.UpdatedAt.UTC().Format(time.RFC3339Nano))
		if record.DeploymentPlanKind == model.DeploymentPlanComposeStack || isCustomScriptRuntime(record) && endpointID != "" {
			var capability model.HostCapability
			if err := s.db.WithContext(ctx).First(&capability, "host_id = ? AND kind = ?", record.HostID, model.HostCapabilityDocker).Error; err != nil {
				return "", err
			}
			if record.DeploymentPlanKind == model.DeploymentPlanComposeStack {
				endpointID = capability.RuntimeID
			} else if endpointID != capability.RuntimeID {
				return "", ErrRuntimeStateUnavailable
			}
			fields = append(fields, fmt.Sprint(capability.UseSudo))
		}
	}
	if endpointID != "" {
		if s.docker == nil {
			return "", errors.New("Docker 服务不可用")
		}
		endpoint, err := s.docker.Find(ctx, endpointID)
		if err != nil {
			return "", err
		}
		if endpoint.ProjectID != projectID || endpoint.DepartmentID != departmentID || !endpoint.IsActive || record.HostID != "" && endpoint.HostID != record.HostID {
			return "", ErrRuntimeStateUnavailable
		}
		fields = append(fields, endpoint.ID, endpoint.UpdatedAt.UTC().Format(time.RFC3339Nano))
	}
	return strings.Join(fields, "\x00"), nil
}
