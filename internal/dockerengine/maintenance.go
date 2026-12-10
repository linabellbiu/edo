package dockerengine

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// BuilderStorageConfig 控制隔离构建器里构建缓存和镜像层的保留量。
// 只在 EDO 自己管理的构建器上生效：本地二进制复用宿主机 Docker，缓存属于用户，不由 EDO 清理。
type BuilderStorageConfig struct {
	Interval time.Duration
	Keep     time.Duration
	MaxBytes int64
}

const (
	// 构建结束后留出余量再回收，避免刚结束的构建又在拉取基础镜像。
	builderMaintenanceIdle    = 10 * time.Minute
	builderMaintenanceTimeout = 30 * time.Minute
	builderMaintenanceOutput  = 2048
)

// StartBuilderMaintenance 定期回收构建器存储。没有独立构建器或间隔不合法时不做任何事。
func (s *Service) StartBuilderMaintenance(ctx context.Context, logger *slog.Logger, cfg BuilderStorageConfig) {
	if strings.TrimSpace(s.config.DockerBuilderHost) == "" || cfg.Interval <= 0 || logger == nil {
		return
	}
	go func() {
		timer := time.NewTimer(cfg.Interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if s.builderIdle(time.Now()) {
				s.pruneBuilderStorage(ctx, logger, cfg)
			}
			timer.Reset(cfg.Interval)
		}
	}()
}

// 构建过程中既不回收也不把新记录当成空闲，避免长任务期间被清理抢走磁盘。
func (s *Service) beginBuilderBuild() {
	if s.builderBuilds == nil {
		return
	}
	s.builderBuilds.active.Add(1)
	s.builderBuilds.last.Store(time.Now().UnixNano())
}

func (s *Service) endBuilderBuild() {
	if s.builderBuilds == nil {
		return
	}
	s.builderBuilds.active.Add(-1)
	s.builderBuilds.last.Store(time.Now().UnixNano())
}

func (s *Service) builderIdle(now time.Time) bool {
	if s.builderBuilds == nil {
		return true
	}
	if s.builderBuilds.active.Load() > 0 {
		return false
	}
	last := s.builderBuilds.last.Load()
	return last == 0 || now.Sub(time.Unix(0, last)) >= builderMaintenanceIdle
}

func (s *Service) pruneBuilderStorage(ctx context.Context, logger *slog.Logger, cfg BuilderStorageConfig) {
	steps := []struct {
		operation string
		arguments []string
	}{
		// 构建缓存占用最大，先回收；悬空镜像层随后清理，不删正在使用的镜像。
		{"docker_builder_cache_prune", builderCachePruneArguments(cfg)},
		{"docker_builder_image_prune", danglingImagePruneArguments()},
	}
	for _, step := range steps {
		output, err := s.runBuilderPrune(ctx, step.arguments)
		if err != nil {
			logger.Warn("构建器存储回收失败，保留现有内容继续运行", "operation", step.operation, "err", err)
			continue
		}
		logger.Info("构建器存储已回收", "operation", step.operation, "output", output)
	}
}

func builderCachePruneArguments(cfg BuilderStorageConfig) []string {
	arguments := []string{"buildx", "prune", "--force"}
	if cfg.Keep > 0 {
		// CLI 只接受整小时，向上取整避免不足一小时时把刚产生的缓存全部删掉。
		hours := int64((cfg.Keep + time.Hour - 1) / time.Hour)
		arguments = append(arguments, "--filter", "until="+strconv.FormatInt(hours, 10)+"h")
	}
	if cfg.MaxBytes > 0 {
		arguments = append(arguments, "--keep-storage", strconv.FormatInt(cfg.MaxBytes, 10))
	}
	return arguments
}

func danglingImagePruneArguments() []string {
	return []string{"image", "prune", "--force"}
}

func (s *Service) runBuilderPrune(ctx context.Context, arguments []string) (string, error) {
	if _, err := exec.LookPath("docker"); err != nil {
		return "", fmt.Errorf("Docker CLI 未安装，无法回收构建器存储: %w", err)
	}
	pruneContext, cancel := context.WithTimeout(ctx, builderMaintenanceTimeout)
	defer cancel()
	// 回收不需要仓库凭据，仍使用独立配置目录，避免读取运行账户的登录状态。
	configDirectory, err := writeDockerCLIConfig(RegistryAuth{})
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(configDirectory)
	command := exec.CommandContext(pruneContext, "docker", arguments...)
	command.Env = dockerBuildEnvironment(s.config.DockerBuilderHost, s.config.DockerBuilderTLSCertPath, configDirectory)
	raw, err := command.CombinedOutput()
	output := truncateBuilderOutput(string(raw))
	if err != nil {
		if pruneContext.Err() != nil {
			return output, fmt.Errorf("回收超过 %s 未完成: %w", builderMaintenanceTimeout, pruneContext.Err())
		}
		return output, fmt.Errorf("回收命令失败: %w", err)
	}
	return output, nil
}

func truncateBuilderOutput(value string) string {
	output := strings.TrimSpace(value)
	runes := []rune(output)
	if len(runes) <= builderMaintenanceOutput {
		return output
	}
	return "…" + string(runes[len(runes)-builderMaintenanceOutput:])
}
