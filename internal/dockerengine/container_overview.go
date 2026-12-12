package dockerengine

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"edo/internal/cache"
	"edo/internal/model"

	"gorm.io/gorm"
)

type ContainerOverview struct {
	Endpoints   int `json:"endpoints"`
	Unavailable int `json:"unavailable"`
	Total       int `json:"total"`
	Abnormal    int `json:"abnormal"`
}

// ContainerOverview 按当前可见连接批量核对快照身份。自然退出的短任务不计为异常。
func (s *Service) ContainerOverview(ctx context.Context) (ContainerOverview, error) {
	result := ContainerOverview{}
	now := time.Now()
	add := func(key string) {
		result.Endpoints++
		items, status := s.containerSnapshots.Get(key, now)
		if status.State != cache.SnapshotOK {
			result.Unavailable++
			return
		}
		result.Total += len(items)
		for _, item := range items {
			if item.State == "dead" || item.State == "restarting" || item.State == "running" && strings.Contains(item.Status, "(unhealthy)") {
				result.Abnormal++
			}
		}
	}
	fail := func(err error) (ContainerOverview, error) {
		slog.Default().ErrorContext(ctx, "读取容器概览失败", "operation", "container_overview", "err", err)
		return ContainerOverview{}, errors.New("读取容器状态失败，请稍后重试")
	}
	_, key, err := s.localContainerSnapshotTarget(ctx)
	if err == nil {
		add(key)
	} else if !errors.Is(err, ErrEndpointNotFound) {
		return fail(err)
	}
	var endpoints []model.DockerEndpoint
	err = s.db.WithContext(ctx).Where("uuid <> ? AND is_active = ?", LocalEndpointID, true).
		FindInBatches(&endpoints, 64, func(_ *gorm.DB, _ int) error {
			hosts, err := s.containerSnapshotHosts(ctx, endpoints)
			if err != nil {
				return err
			}
			for _, endpoint := range endpoints {
				host := hosts[endpoint.HostID]
				if endpoint.HostID != "" && (host.ID == "" || host.ProjectID != endpoint.ProjectID || host.DepartmentID != endpoint.DepartmentID) {
					continue
				}
				add(containerSnapshotIdentity(endpoint, host, time.Time{}))
			}
			return nil
		}).Error
	if err != nil {
		return fail(err)
	}
	return result, nil
}
