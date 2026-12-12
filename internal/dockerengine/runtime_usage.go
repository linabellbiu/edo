package dockerengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"edo/internal/model"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"golang.org/x/sync/errgroup"
)

// UsageContainerIDs 仅在检查运行状态时确认了发布归属后采样，不能把同名实例当成原容器。
// 多服务 Compose 已在 inspectComposeProjectContainer 核对项目、目录、服务和实际容器 ID。
func (s RuntimeState) UsageContainerIDs(targetID, deploymentID string) []string {
	stack := s.Kind == "compose" && s.RuntimeID != ""
	if !stack && (targetID == "" || deploymentID == "" || targetID != s.managedTarget || deploymentID != s.managedRelease) {
		return nil
	}
	if s.Kind == "docker" && s.Running && s.ResourceID != "" {
		return []string{s.ResourceID}
	}
	var ids []string
	for _, service := range s.Services {
		for _, item := range service.Containers {
			if item.Running {
				ids = append(ids, item.ID)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// UsageGeneration 标识参与汇总的实际容器及本次启动，不依赖 EDO 进程或列表顺序。
// 仅用于区分历史样本，采集前仍需通过 UsageContainerIDs 复核发布归属。
func (s RuntimeState) UsageGeneration() string {
	var identities []string
	add := func(id string, startedAt *time.Time, restarts int) {
		start := ""
		if startedAt != nil && !startedAt.IsZero() {
			start = startedAt.UTC().Format(time.RFC3339Nano)
		}
		identities = append(identities, id+"\x00"+start+"\x00"+strconv.Itoa(restarts))
	}
	switch s.Kind {
	case "docker":
		if s.Running && s.ResourceID != "" {
			add(s.ResourceID, s.usageStartedAt, s.usageRestartCount)
		}
	case "compose":
		for _, service := range s.Services {
			for _, item := range service.Containers {
				if item.Running && item.ID != "" {
					add(item.ID, item.StartedAt, item.RestartCount)
				}
			}
		}
	}
	if len(identities) == 0 {
		return ""
	}
	slices.Sort(identities)
	sum := sha256.Sum256([]byte(strings.Join(slices.Compact(identities), "\x00")))
	return hex.EncodeToString(sum[:])
}

// SampleContainerUsage 仅供后台部署采集使用。由 Docker 在单次请求内采两次计数器，非流式返回。
// 一个容器缺测时整个样本缺测，避免把缺失的服务当成零用量。
func (s *Service) SampleContainerUsage(ctx context.Context, endpointID string, ids []string) (model.RuntimeUsageSample, error) {
	if len(ids) == 0 || len(ids) > 256 {
		return model.RuntimeUsageSample{}, ErrRuntimeControlInvalid
	}
	for _, id := range ids {
		if _, err := hex.DecodeString(id); err != nil || len(id) != 64 {
			return model.RuntimeUsageSample{}, ErrDiagnosticIdentity
		}
	}
	api, err := s.executionClient(ctx, endpointID)
	if err != nil {
		return model.RuntimeUsageSample{}, err
	}
	defer api.Close()
	group, request := errgroup.WithContext(ctx)
	group.SetLimit(4)
	points := make([]model.RuntimeUsageSample, len(ids))
	for i, id := range ids {
		if request.Err() != nil {
			break
		}
		group.Go(func() error {
			result, err := api.ContainerStats(request, id, client.ContainerStatsOptions{IncludePreviousSample: true})
			if err != nil {
				return err
			}
			defer result.Body.Close()
			var stats container.StatsResponse
			if err := json.NewDecoder(io.LimitReader(result.Body, 1<<20)).Decode(&stats); err != nil {
				return err
			}
			points[i], err = containerUsage(id, stats)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return model.RuntimeUsageSample{}, err
	}
	if ctx.Err() != nil {
		return model.RuntimeUsageSample{}, ctx.Err()
	}
	var total model.RuntimeUsageSample
	for _, point := range points {
		if total.At.IsZero() || point.At.Before(total.At) {
			total.At = point.At
		}
		if math.MaxUint64-total.MemoryBytes < point.MemoryBytes {
			return model.RuntimeUsageSample{}, ErrRuntimeStateUnavailable
		}
		total.MemoryBytes += point.MemoryBytes
		total.CPUMillicores += point.CPUMillicores
	}
	return total, nil
}

func containerUsage(id string, stats container.StatsResponse) (model.RuntimeUsageSample, error) {
	if stats.ID != id || stats.PreRead.IsZero() || !stats.Read.After(stats.PreRead) {
		return model.RuntimeUsageSample{}, ErrRuntimeStateUnavailable
	}
	current, previous := stats.CPUStats, stats.PreCPUStats
	cpus := int(current.OnlineCPUs)
	if cpus == 0 {
		cpus = len(current.CPUUsage.PercpuUsage)
	}
	if cpus == 0 || previous.SystemUsage == 0 || current.SystemUsage <= previous.SystemUsage ||
		current.CPUUsage.TotalUsage < previous.CPUUsage.TotalUsage || stats.MemoryStats.Usage == 0 && stats.MemoryStats.Limit == 0 {
		return model.RuntimeUsageSample{}, ErrRuntimeStateUnavailable
	}
	// 使用 Docker 的 CPU 差分口径，1 核为 1000m。扣除 cgroup v1/v2 的可回收文件缓存。
	cpuDelta := current.CPUUsage.TotalUsage - previous.CPUUsage.TotalUsage
	systemDelta := current.SystemUsage - previous.SystemUsage
	memory := stats.MemoryStats.Usage
	inactive, ok := stats.MemoryStats.Stats["total_inactive_file"]
	if !ok {
		inactive = stats.MemoryStats.Stats["inactive_file"]
	}
	if inactive < memory {
		memory -= inactive
	}
	return model.RuntimeUsageSample{At: stats.Read.UTC(), CPUMillicores: 1000 * float64(cpus) * float64(cpuDelta) / float64(systemDelta), MemoryBytes: memory}, nil
}
