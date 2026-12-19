package buildagent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"edo/internal/cicd"
	"edo/internal/dockerengine"
	"edo/internal/repository"
)

func (a *agent) configureWorkspace() error {
	dir := os.Getenv("EDO_AGENT_GIT_DIRECTORY")
	if dir == "" {
		dir = "/run/secrets/edo-agent-git"
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			dir = ""
		}
	}
	git, err := repository.NewAgentGit(dir)
	if err != nil {
		return fmt.Errorf("读取构建机 Git 配置失败: %w", err)
	}
	a.git = git
	root := os.Getenv("EDO_AGENT_CACHE_DIRECTORY")
	if root == "" {
		home, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		root = filepath.Join(home, "edo-agent")
	}
	// 即使重复使用旧卷，重新登记或切换控制面也不会复用其他实例的私有代码。
	id, _, _ := strings.Cut(a.token, ".")
	namespace := sha256.Sum256([]byte(a.base + "\x00" + id))
	a.cacheRoot = filepath.Join(root, fmt.Sprintf("%x", namespace))
	return os.MkdirAll(a.cacheRoot, 0700)
}

func (a *agent) checkout(ctx context.Context, key string, src repository.AgentSource, destination string, out io.Writer) error {
	hit, err := a.git.Checkout(ctx, src, filepath.Join(a.cacheRoot, "git"), destination)
	if err != nil {
		// 远端响应不可信，不把远端正文、仓库地址或凭据拼进任务日志。
		a.logger.ErrorContext(ctx, "构建机检出固定版本失败", "operation", "agent_git_checkout", "task_id", key, "repository_id", src.RepositoryID, "err", err)
		if message := repository.RemoteErrorMessage(err); message != "" {
			return errors.New(message)
		}
		return errors.New("构建机检出失败，请检查仓库连接、只读凭据和固定提交")
	}
	if hit {
		fmt.Fprintln(out, "已从构建机 Git 缓存检出固定提交")
	} else {
		fmt.Fprintln(out, "已在构建机拉取并检出固定提交")
	}
	return nil
}

func (a *agent) restoreCache(ctx context.Context, d Definition, in dockerengine.ScriptContainerInput, root string) (string, error) {
	if d.Source == nil || d.Cache == nil || !slices.Equal(in.CachePaths, d.Cache.Paths) {
		return "", cicd.ErrInvalidCache
	}
	platform := in.Platform
	if platform == "" {
		// 自动平台跟随当前 Docker 引擎，避免切换引擎后复用其他架构的二进制依赖。
		a.mu.Lock()
		platform = a.platform
		a.mu.Unlock()
		if platform == "" {
			return "", ErrUnavailable
		}
	}
	cacheKey, err := cicd.CacheKey(ctx, d.Source.ProjectID, d.Source.RepositoryID, platform, in.Image, in.SourceDirectory, *d.Cache)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	hit, err := cicd.RestoreCache(root, cacheKey, in.SourceDirectory, *d.Cache)
	if err != nil {
		return "", err
	}
	if hit {
		fmt.Fprintln(in.Stdout, "已恢复构建机本地依赖缓存")
	} else {
		fmt.Fprintln(in.Stdout, "未命中构建机依赖缓存，任务成功后保存")
	}
	return cacheKey, nil
}

func (a *agent) runScript(ctx context.Context, key string, d Definition, dir, source, bundle string, logs *logBuffer) (dockerengine.ScriptContainerResult, bool, error) {
	in := *d.Script
	in.SourceDirectory = source
	in.Stdout, in.Stderr = logWriter{logs, false}, logWriter{logs, true}
	// 远端不能指定构建机的宿主输出路径。
	in.OutputDirectory, in.CacheOutputDirectory = "", ""
	archive := in.ArtifactPath != "" || len(in.NamedOutputs) > 0
	if archive {
		in.OutputDirectory = filepath.Join(bundle, "result", "artifact")
	}
	var cacheKey string
	cacheRoot := filepath.Join(a.cacheRoot, "dependencies")
	if d.Source != nil && (d.Cache != nil || len(in.CachePaths) > 0) {
		var err error
		cacheKey, err = a.restoreCache(ctx, d, in, cacheRoot)
		if err != nil {
			a.logger.ErrorContext(ctx, "恢复构建机依赖缓存失败", "operation", "agent_cache_restore", "task_id", key, "err", err)
			return dockerengine.ScriptContainerResult{}, false, cicd.ErrInvalidCache
		}
		// 缓存导出目录始终在回传归档之外，任务结束后与工作区一起清理。
		in.CacheOutputDirectory = filepath.Join(dir, "cache-output")
	} else if len(in.CachePaths) > 0 {
		// 兼容由旧控制面准备源码和依赖缓存的任务。
		in.CacheOutputDirectory = filepath.Join(bundle, "result", "cache")
		archive = true
	}
	for _, target := range []string{in.OutputDirectory, in.CacheOutputDirectory} {
		if target != "" {
			if err := os.MkdirAll(target, 0700); err != nil {
				return dockerengine.ScriptContainerResult{}, false, err
			}
		}
	}
	result, err := a.engine.RunScriptContainer(ctx, in)
	if err == nil && ctx.Err() == nil && result.ExitCode == 0 && cacheKey != "" && len(result.CachePaths) > 0 {
		if saveErr := cicd.SaveCache(cacheRoot, cacheKey, result.CachePaths); saveErr != nil {
			a.logger.WarnContext(ctx, "保存构建机依赖缓存失败", "operation", "agent_cache_save", "task_id", key, "err", saveErr)
			fmt.Fprintln(in.Stderr, "本地依赖缓存未保存，任务结果不受影响")
		} else {
			fmt.Fprintln(in.Stdout, "已保存构建机本地依赖缓存")
		}
	}
	result.ArtifactPath = ""
	result.CachePaths = nil
	return result, archive, err
}
