package buildagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"

	"edo/internal/cicd"
	"edo/internal/config"
	"edo/internal/dockerengine"
	"edo/internal/repository"
)

type agent struct {
	base, token string
	platform    string
	client      *http.Client
	engine      *dockerengine.Service
	git         *repository.AgentGit
	cacheRoot   string
	logger      *slog.Logger
	mu          sync.Mutex
	tasks       map[string]context.CancelFunc
	released    chan struct{}
	reportNow   chan struct{}
}

// Run 不启动 HTTP 监听。只接受 HTTPS，回环地址允许用于同机联调。
func Run(ctx context.Context, logger *slog.Logger) error {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("EDO_AGENT_URL")), "/")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!(u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return errors.New("请将 EDO_AGENT_URL 设置为控制面的 HTTPS 地址")
	}
	file := os.Getenv("EDO_AGENT_TOKEN_FILE")
	if file == "" {
		file = "/run/secrets/edo-agent"
	}
	data, err := os.ReadFile(file)
	if err != nil || len(data) > 182 || !strings.Contains(string(data), ".") {
		return errors.New("构建机令牌文件无效或不可读")
	}
	cfg, err := config.AgentRuntime()
	if err != nil {
		return err
	}
	engine := dockerengine.NewService(nil, nil, cfg)
	engine.StartBuilderMaintenance(ctx, logger, dockerengine.BuilderStorageConfig{Interval: cfg.BuilderGCInterval, Keep: cfg.BuilderGCKeep, MaxBytes: cfg.BuilderGCMaxBytes})
	a := &agent{base: base + "/api/v1/build-agent/", token: strings.TrimSpace(string(data)), engine: engine, logger: logger,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, tasks: map[string]context.CancelFunc{}}
	if err := a.configureWorkspace(); err != nil {
		logger.ErrorContext(ctx, "准备构建机工作区失败", "operation", "agent_workspace", "err", err)
		return errors.New("构建机工作区不可用，请检查缓存目录和 Git 配置")
	}
	a.loop(ctx)
	return nil
}

func (a *agent) post(ctx context.Context, action, key string, body io.Reader) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+action, body)
	if err != nil {
		return nil, ErrInvalid
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if key != "" {
		req.Header.Set(taskHeader, key)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 && resp.StatusCode != 408 {
			return nil, fmt.Errorf("%w (HTTP %d)", ErrUnavailable, resp.StatusCode)
		}
		return nil, fmt.Errorf("控制面暂不可用 (HTTP %d)", resp.StatusCode)
	}
	return resp.Body, nil
}
func (a *agent) exchange(ctx context.Context, action, key string, in, out any, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var data []byte
	if in != nil {
		var err error
		data, err = json.Marshal(in)
		if err != nil {
			return err
		}
	}
	body, err := a.post(ctx, action, key, bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(body, 8192)).Decode(out)
}

func delay(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// 拉取与执行分离。控制面预占名额，构建机仍按实际退出数量把关。
func (a *agent) acquire(ctx context.Context, next offer, cancel context.CancelFunc) bool {
	if next.Capacity < 1 || next.Capacity > maxCapacity {
		return false
	}
	for ctx.Err() == nil {
		a.mu.Lock()
		if _, exists := a.tasks[next.ID]; exists {
			a.mu.Unlock()
			return false
		}
		if len(a.tasks) < next.Capacity {
			a.tasks[next.ID] = cancel
			a.mu.Unlock()
			return true
		}
		a.mu.Unlock()
		select {
		case <-a.released:
		case <-ctx.Done():
			return false
		}
	}
	return false
}

func (a *agent) release(key string, canceled bool) {
	a.mu.Lock()
	delete(a.tasks, key)
	a.mu.Unlock()
	select {
	case a.released <- struct{}{}:
	default:
	}
	if canceled {
		select {
		case a.reportNow <- struct{}{}:
		default:
		}
	}
}

func (a *agent) loop(ctx context.Context) {
	a.released = make(chan struct{}, 1)
	a.reportNow = make(chan struct{}, 1)
	var group sync.WaitGroup
	group.Go(func() { a.heartbeats(ctx) })
	defer group.Wait()
	for ctx.Err() == nil {
		var next offer
		if err := a.exchange(ctx, "poll", "", nil, &next, 70*time.Second); err != nil {
			if ctx.Err() != nil {
				return
			}
			a.logger.Warn("拉取构建任务失败", "operation", "agent_poll", "err", err)
			delay(ctx, 2*time.Second)
			continue
		}
		if next.ID == "" {
			continue
		}
		key := next.ID
		taskCtx, cancel := context.WithCancel(ctx)
		if !a.acquire(taskCtx, next, cancel) {
			cancel()
			continue
		}
		group.Go(func() {
			defer cancel()
			defer func() { a.release(key, taskCtx.Err() != nil) }()
			if err := a.execute(taskCtx, key); err != nil && taskCtx.Err() == nil {
				a.logger.Error("构建机任务未完成", "operation", "agent_execute", "task_id", key, "err", err)
			}
		})
	}
}

func (a *agent) heartbeats(ctx context.Context) {
	interval := time.Duration(DefaultTiming().Heartbeat) * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		b := heartbeat{LocalCheckout: a.git != nil, Metrics: Metrics{Platform: "linux/" + runtime.GOARCH}}
		probe, stop := context.WithTimeout(ctx, min(interval/2, 2*time.Second))
		arch, err := a.engine.BuilderArchitecture(probe)
		if err == nil {
			b.Platform = "linux/" + string(arch)
			b.Ready = true
		} else {
			a.logger.Warn("构建引擎暂不可用", "operation", "agent_builder_probe", "err", err)
		}
		if usage, err := cpu.PercentWithContext(probe, 0, false); err == nil && len(usage) > 0 {
			b.CPU = usage[0]
		} else {
			b.Ready = false
			a.logger.Warn("采集处理器负载失败，暂停领取任务", "operation", "agent_cpu", "err", err)
		}
		if usage, err := mem.VirtualMemoryWithContext(probe); err == nil {
			b.Memory = usage.UsedPercent
		} else {
			b.Ready = false
			a.logger.Warn("采集内存负载失败，暂停领取任务", "operation", "agent_memory", "err", err)
		}
		stop()
		a.mu.Lock()
		if b.Ready {
			a.platform = b.Platform
		}
		for key := range a.tasks {
			b.Tasks = append(b.Tasks, key)
		}
		b.Running = len(b.Tasks)
		a.mu.Unlock()
		var reply heartbeatReply
		if err := a.exchange(ctx, "heartbeat", "", b, &reply, min(interval, 4*time.Second)); err != nil {
			if ctx.Err() != nil {
				return
			}
			a.logger.Warn("上报构建机心跳失败", "operation", "agent_heartbeat", "err", err)
			delay(ctx, min(interval, time.Second))
			continue
		}
		a.mu.Lock()
		for _, key := range reply.Cancel {
			if cancel := a.tasks[key]; cancel != nil {
				cancel()
			}
		}
		a.mu.Unlock()
		if reply.Timing.valid() {
			interval = time.Duration(reply.Heartbeat) * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-a.reportNow:
		case <-time.After(interval - time.Since(start)):
		}
	}
}

func retry(ctx context.Context, send func() error) error {
	for {
		err := send()
		if err == nil || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrInvalid) {
			return err
		}
		if !delay(ctx, time.Second) {
			return ctx.Err()
		}
	}
}

func (a *agent) execute(parent context.Context, key string) error {
	dir, err := os.MkdirTemp("", "edo-agent-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	transfer, stop := context.WithTimeout(parent, 10*time.Minute)
	defer stop()
	var request io.Reader
	if a.git != nil {
		data, err := json.Marshal(a.git.Bindings())
		if err != nil {
			return err
		}
		request = bytes.NewReader(data)
	}
	body, err := a.post(transfer, "start", key, request)
	if err != nil {
		return err
	}
	var d Definition
	err = readFrame(body, &d)
	if err != nil {
		body.Close()
		return err
	}
	// 控制面在准备完检出信息后才计算剩余时间，不能重复扣除代检出耗时。
	ctx, cancel := context.WithTimeout(parent, d.Timeout)
	defer cancel()
	direct := d.Source != nil && d.Source.CloneURL != ""
	source := filepath.Join(dir, "src")
	if !direct {
		source, err = readArchive(body, dir, true)
	}
	body.Close()
	stop()
	result := Result{}
	bundle := filepath.Join(dir, "export")
	archive := false
	if err == nil {
		logs := &logBuffer{}
		finished := make(chan error, 1)
		go func() { finished <- logs.flush(ctx, a, key) }()
		if direct {
			err = a.checkout(ctx, key, *d.Source, source, logWriter{logs, false})
		}
		if err == nil && d.Script != nil {
			result.Script, archive, err = a.runScript(ctx, key, d, dir, source, bundle, logs)
		} else if err == nil {
			var dockerfile string
			source, dockerfile, err = cicd.BuildPaths(source, d.ContextPath, d.Dockerfile)
			if err == nil {
				result.Image, err = a.engine.BuildAndPushArtifactWithOptions(ctx, source, dockerfile, d.Image, d.Registry, d.Options, d.Timeout, logWriter{logs, false})
			}
		}
		if err != nil {
			// 引擎错误可能含任务环境，仅通过控制面原有的脱敏日志通道传递。
			fmt.Fprintln(logWriter{logs, true}, err)
		}
		logs.finish()
		if logErr := <-finished; logErr != nil {
			return logErr
		}
	}
	result.Failed = err != nil
	if !archive || result.Failed {
		bundle = ""
	}
	return retry(ctx, func() error { return a.upload(ctx, key, result, bundle) })
}

func (a *agent) upload(ctx context.Context, key string, r Result, dir string) error {
	reader, writer := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		err := writeFrame(writer, r)
		if err == nil && dir != "" {
			zip, _ := gzip.NewWriterLevel(writer, gzip.BestSpeed)
			tw := tar.NewWriter(zip)
			err = tw.AddFS(os.DirFS(dir))
			if err == nil {
				err = tw.Close()
			}
			if err == nil {
				err = zip.Close()
			}
		}
		writer.CloseWithError(err)
		finished <- err
	}()
	body, err := a.post(ctx, "result", key, reader)
	reader.Close()
	writeErr := <-finished
	if err != nil {
		return err
	}
	body.Close()
	return writeErr
}
