package dockerengine

import (
	"context"
	"log/slog"
	"time"

	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"edo/internal/logredact"
	"edo/internal/model"
)

// ContainerPlatform 区分容器实际选中的镜像和运行该容器的 Docker 主机。
type ContainerPlatform struct {
	ImageArchitecture model.HostArchitecture `json:"image_architecture,omitempty"`
	HostArchitecture  model.HostArchitecture `json:"host_architecture,omitempty"`
}

func manifestPlatform(descriptor *ocispec.Descriptor) ContainerPlatform {
	var platform ContainerPlatform
	if descriptor != nil && descriptor.Platform != nil {
		platform.ImageArchitecture, _ = model.NormalizeHostArchitecture(descriptor.Platform.Architecture)
	}
	return platform
}

// 仅在后台采集。旧引擎可能没有清单平台，只用固定镜像 ID 补查，不能按可能漂移的标签查询。
func collectContainerPlatforms(ctx context.Context, api *client.Client, endpoint string, items, previous []Container) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var host model.HostArchitecture
	server, err := api.ServerVersion(probe, client.ServerVersionOptions{})
	if err != nil {
		slog.WarnContext(ctx, "读取 Docker 主机架构失败", "operation", "docker_snapshot_platform", "endpoint_id", endpoint, "err", logredact.Text(err.Error()))
	} else {
		host, _ = model.NormalizeHostArchitecture(server.Arch)
	}
	// 同一连接版本内复用不可变镜像的结果，限制单轮查询数，失败不影响容器状态。
	known := make(map[string]model.HostArchitecture)
	for _, item := range previous {
		if item.ImageArchitecture != "" && IsValidImageID(item.ImageID) {
			known[item.ImageID] = item.ImageArchitecture
		}
	}
	remaining := 32
	for i := range items {
		item := &items[i]
		item.HostArchitecture = host
		if item.ImageArchitecture != "" || !IsValidImageID(item.ImageID) {
			continue
		}
		if arch, ok := known[item.ImageID]; ok {
			item.ImageArchitecture = arch
			continue
		}
		if remaining == 0 || probe.Err() != nil {
			continue
		}
		remaining--
		image, err := api.ImageInspect(probe, item.ImageID)
		if err != nil {
			slog.DebugContext(ctx, "读取容器镜像架构失败", "operation", "docker_snapshot_image_platform", "endpoint_id", endpoint, "image_id", item.ImageID, "err", logredact.Text(err.Error()))
		} else if image.ID == item.ImageID {
			item.ImageArchitecture, _ = model.NormalizeHostArchitecture(image.Architecture)
		}
		known[item.ImageID] = item.ImageArchitecture
	}
}
