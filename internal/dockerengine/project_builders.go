package dockerengine

import (
	"context"
	"errors"
	"io"
	"net/url"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"edo/internal/config"
)

var ErrProjectBuilderUnavailable = errors.New("项目构建器不可用，请检查连接或稍后重试")

type builderScheduler struct {
	pools map[string]*projectBuildPool
	err   error
}

type projectBuildPool struct {
	mu      sync.Mutex
	slots   *semaphore.Weighted
	nodes   []builderNode
	cursor  int
	changed chan struct{}
}

type builderNode struct {
	endpoint config.ProjectBuilder
	active   int
	cooldown time.Time
}

func newBuilderScheduler(runtime config.Runtime) *builderScheduler {
	entries, err := runtime.ProjectBuilders()
	scheduler := &builderScheduler{pools: make(map[string]*projectBuildPool), err: err}
	for _, entry := range entries {
		pool := scheduler.pools[entry.ProjectID]
		if pool == nil {
			pool = &projectBuildPool{changed: make(chan struct{})}
			scheduler.pools[entry.ProjectID] = pool
		}
		pool.nodes = append(pool.nodes, builderNode{endpoint: entry})
	}
	for _, pool := range scheduler.pools {
		var total int64
		for _, node := range pool.nodes {
			total += int64(node.endpoint.Capacity)
		}
		pool.slots = semaphore.NewWeighted(total)
	}
	return scheduler
}

func (s *Service) HasProjectBuilders(projectID string) bool {
	return s.projectBuilders != nil && (s.projectBuilders.err != nil || s.projectBuilders.pools[projectID] != nil)
}

// BuilderLease 只暴露镜像构建入口。不能将构建端点用于部署、终端或项目资源读取。
type BuilderLease struct {
	pool    *projectBuildPool
	number  int
	service *Service
	release sync.Once
}

func (l *BuilderLease) Number() int { return l.number }

func (l *BuilderLease) BuildAndPushArtifactWithOptions(ctx context.Context, directory, dockerfile, image string, registry RegistryAuth, options BuildOptions, timeout time.Duration, output io.Writer) (BuiltImage, error) {
	return l.service.BuildAndPushArtifactWithOptions(ctx, directory, dockerfile, image, registry, options, timeout, output)
}

func (l *BuilderLease) ConnectionRedactions() []string {
	host := l.service.config.DockerBuilderHost
	parsed, _ := url.Parse(host)
	return []string{host, parsed.Host, l.service.config.DockerBuilderTLSCertPath}
}

func (l *BuilderLease) Release(cause error) {
	l.release.Do(func() {
		pool := l.pool
		pool.mu.Lock()
		node := &pool.nodes[l.number-1]
		node.active--
		if cause != nil && IsRetryableBuildError(cause) && !errors.Is(cause, context.Canceled) {
			node.cooldown = time.Now().Add(15 * time.Second)
		}
		close(pool.changed)
		pool.changed = make(chan struct{})
		pool.mu.Unlock()
		pool.slots.Release(1)
	})
}

// AcquireProjectBuilder 复用上层工作任务的取消与超时。项目独立排队，同负载节点轮转。
func (s *Service) AcquireProjectBuilder(ctx context.Context, projectID string) (*BuilderLease, error) {
	if s.projectBuilders == nil || s.projectBuilders.err != nil || s.projectBuilders.pools[projectID] == nil {
		return nil, ErrProjectBuilderUnavailable
	}
	pool := s.projectBuilders.pools[projectID]
	if err := pool.slots.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			pool.slots.Release(1)
			return nil, err
		}
		pool.mu.Lock()
		index, earliest := pool.next(time.Now())
		if index >= 0 {
			node := &pool.nodes[index]
			node.active++
			pool.cursor = (index + 1) % len(pool.nodes)
			runtime := s.config
			runtime.DockerBuilderHost, runtime.DockerBuilderTLSCertPath = node.endpoint.Host, node.endpoint.TLSCertPath
			runtime.DockerBuilderPools = ""
			pool.mu.Unlock()
			// CLI 与 SDK 必须固定在同一端点，每次申请都创建独立配置。
			return &BuilderLease{pool: pool, number: index + 1, service: &Service{config: runtime, builderBuilds: &builderBuildState{}}}, nil
		}
		wakeup := pool.changed
		pool.mu.Unlock()
		if earliest.IsZero() {
			pool.slots.Release(1)
			return nil, ErrProjectBuilderUnavailable
		}
		timer := time.NewTimer(time.Until(earliest))
		select {
		case <-ctx.Done():
		case <-wakeup:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (p *projectBuildPool) next(now time.Time) (int, time.Time) {
	best := -1
	var earliest time.Time
	for offset := range p.nodes {
		i := (p.cursor + offset) % len(p.nodes)
		node := p.nodes[i]
		if node.active >= node.endpoint.Capacity {
			continue
		}
		if now.Before(node.cooldown) {
			if earliest.IsZero() || node.cooldown.Before(earliest) {
				earliest = node.cooldown
			}
			continue
		}
		if best < 0 || node.active*p.nodes[best].endpoint.Capacity < p.nodes[best].active*node.endpoint.Capacity {
			best = i
		}
	}
	return best, earliest
}
