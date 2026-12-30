package buildagent

import (
	"context"
	"io"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/repository"
)

type Metrics struct {
	CPU      float64 `json:"cpu"`
	Memory   float64 `json:"memory"`
	Platform string  `json:"platform"`
	Running  int     `json:"running"`
	Ready    bool    `json:"ready"`
}
type heartbeatReply struct {
	Timing
	Cancel []string `json:"cancel,omitempty"`
}
type heartbeat struct {
	Metrics
	LocalCheckout bool     `json:"local_checkout"`
	LocalImages   bool     `json:"local_images,omitempty"`
	Tasks         []string `json:"tasks"`
}

// 已领取的任务在构建机确认退出前保留并发名额。
type stoppingTask struct {
	seen bool
	done chan struct{}
}

type machine struct {
	stopping map[string]*stoppingTask
	Metrics
	last          time.Time
	lastPoll      time.Time
	order         uint64
	active        int
	untracked     int
	polling       bool
	removing      bool
	localCheckout bool
	localImages   bool
}

func (m *machine) busy() int { return m.active + m.untracked + len(m.stopping) }

// 距上限不足 20 个百分点时按剩余空间收紧并发。仅影响后续领取，不抢占已开始的任务。
func (m *machine) limit(n Node) int {
	const band = 20
	ceiling := n.LoadLimit
	if ceiling == 0 {
		ceiling = defaultLoadLimit
	}
	headroom := float64(ceiling) - max(m.CPU, m.Memory)
	if headroom <= 0 {
		return 0
	}
	return min(n.Capacity, int(math.Ceil(float64(n.Capacity)*headroom/float64(min(band, ceiling)))))
}

func (m *machine) online(now time.Time, t Timing) bool {
	return !m.last.IsZero() && now.Sub(m.last) < time.Duration(t.Offline)*time.Second
}
func (h *Hub) signal() {
	close(h.changed)
	h.changed = make(chan struct{})
	h.signalView()
}

func (h *Hub) signalView() {
	if h.viewChanged != nil {
		close(h.viewChanged)
		h.viewChanged = nil
	}
}

func (h *Hub) beat(id string, b heartbeat) (heartbeatReply, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.runtime[id]
	if m == nil || b.CPU < 0 || b.CPU > 100 || b.Memory < 0 || b.Memory > 100 || b.Running < 0 || b.Running > maxCapacity || len(b.Tasks) > maxCapacity ||
		(b.Platform != "linux/amd64" && b.Platform != "linux/arm64") {
		return heartbeatReply{}, ErrInvalid
	}
	m.last = h.now()
	m.Metrics = b.Metrics
	m.localCheckout = b.LocalCheckout
	m.localImages = b.LocalImages
	// 取消指令生效前，控制面已结束但机器仍在执行的任务也占用并发。
	m.untracked = max(0, b.Running-len(b.Tasks))
	reply := heartbeatReply{Timing: h.cfg.Timing}
	if m.active > 0 {
		h.reconcileTasks(id, b, m.last)
	}
	for key, stop := range m.stopping {
		// 第一个心跳可能在领取前已经发出。看到一次取消周期后，再以任务消失为退出确认。
		if stop.seen && !slices.Contains(b.Tasks, key) {
			delete(m.stopping, key)
			close(stop.done)
		} else {
			stop.seen = true
		}
	}
	for _, key := range b.Tasks {
		j := h.jobs[key]
		if j != nil && j.owner == id && j.ctx.Err() == nil {
			continue
		}
		if (j == nil || j.owner != id) && m.stopping[key] == nil {
			m.untracked++
		}
		reply.Cancel = append(reply.Cancel, key)
	}
	if len(h.queue) > 0 {
		h.signal()
	} else {
		h.signalView()
	}
	return reply, nil
}

// 断网期间无法判断任务是否仍在执行。只在恢复心跳后，由连续完整的任务清单确认任务丢失。
func (h *Hub) reconcileTasks(id string, b heartbeat, now time.Time) {
	for _, j := range h.jobs {
		if j.owner != id || !j.started || j.ctx.Err() != nil {
			continue
		}
		if b.Running != len(b.Tasks) || slices.Contains(b.Tasks, j.id) {
			j.missingSince = time.Time{}
			continue
		}
		// 第一次心跳可能在接单前已经发出，至少再等一个离线判定周期。
		if j.missingSince.IsZero() {
			j.missingSince = now
			continue
		}
		// 结果或日志还在传输时交给下一次心跳核对，不能持有调度锁等待网络。
		if now.Sub(j.missingSince) < time.Duration(h.cfg.Offline)*time.Second || !j.ioMu.TryLock() {
			continue
		}
		if !j.closed {
			j.closed = true
			close(j.done)
		}
		j.ioMu.Unlock()
	}
}

// 最忙的资源决定负载。相同压力下先比较容量占用，再轮转。预占也计入并发。
func (h *Hub) best(j *task, platform string, now time.Time) string {
	var best string
	var load, occupancy float64
	var order uint64
	for _, n := range h.cfg.Nodes {
		if !n.Enabled || n.Project != j.project {
			continue
		}
		m := h.runtime[n.ID]
		if m.removing || !m.online(now, h.cfg.Timing) || !m.Ready || (!m.polling && now.Sub(m.lastPoll) >= time.Duration(h.cfg.Offline)*time.Second) {
			continue
		}
		if platform != "" && platform != m.Platform || !j.supportedBy(m) {
			continue
		}
		busy := m.busy()
		if busy >= m.limit(n.Node) {
			continue
		}
		ratio := float64(busy) / float64(n.Capacity)
		pressure := math.Max(ratio, max(m.CPU, m.Memory)/100)
		if best == "" || pressure < load || pressure == load && (ratio < occupancy || ratio == occupancy && m.order < order) {
			best, load, occupancy, order = n.ID, pressure, ratio, m.order
		}
	}
	return best
}

// 心跳平台是 Docker daemon 的原生架构，Dockerfile 的平台是 Buildx 的产出目标。
// 先找可用的原生构建机；跨架构时仍原样传递 --platform，不按构建机改写目标。
func (h *Hub) bestForTask(j *task, now time.Time) string {
	id := h.best(j, j.platform, now)
	if id != "" || !j.crossBuild() {
		return id
	}
	return h.best(j, "", now)
}

func (j *task) supportedBy(m *machine) bool {
	return (j.Checkout == nil || m.localCheckout) && (j.LocalImage == "" || m.localImages)
}

func (j *task) crossBuild() bool {
	return j.Script == nil && j.Dockerfile != "" && (j.Image != "" || j.LocalImage != "") && j.platform != "" && j.Options.Platform == j.platform
}

type offer struct {
	Capacity int    `json:"capacity,omitempty"`
	ID       string `json:"id,omitempty"`
	Timing
}

// 在同一个临界区选机并占用位置。只有尚未领取执行内容的请求可以重新排队。
func (h *Hub) poll(ctx context.Context, id string) (offer, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.runtime[id]
	if m == nil || m.polling {
		return offer{}, ErrUnavailable
	}
	start := h.now()
	m.polling = true
	defer func() { m.polling = false; m.lastPoll = h.now() }()
	for {
		if err := ctx.Err(); err != nil {
			return offer{}, err
		}
		if h.runtime[id] != m {
			return offer{}, ErrUnavailable
		}
		now := h.now()
		m.lastPoll = now
		next := offer{Timing: h.cfg.Timing}
		for _, j := range h.jobs {
			if j.owner != "" && !j.started && now.Sub(j.assigned) >= time.Duration(h.cfg.Offline)*time.Second {
				h.runtime[j.owner].active--
				h.signalView()
				j.owner = ""
				h.queue = append(h.queue, j)
			}
		}
		for i, j := range h.queue {
			if j.ctx.Err() != nil || h.bestForTask(j, now) != id {
				continue
			}
			h.queue = slices.Delete(h.queue, i, i+1)
			j.owner, j.assigned = id, now
			h.sequence++
			m.order = h.sequence
			m.active++
			next.ID = j.id
			for _, n := range h.cfg.Nodes {
				if n.ID == id {
					next.Capacity = n.Capacity
					break
				}
			}
			h.signal()
			return next, nil
		}
		remaining := time.Duration(h.cfg.Wait)*time.Second - now.Sub(start)
		if remaining <= 0 {
			return next, nil
		}
		wake := h.changed
		h.mu.Unlock()
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer.C:
		}
		timer.Stop()
		h.mu.Lock()
	}
}

type Definition struct {
	Source      *repository.AgentSource    `json:",omitempty"`
	Cache       *model.WorkflowCacheConfig `json:",omitempty"`
	ContextPath string                     `json:",omitempty"`
	Image       string
	// 本地目标与推送目标互斥，不给旧构建机下发可被误推送的镜像名。
	LocalImage string `json:",omitempty"`
	Dockerfile string
	Registry   dockerengine.RegistryAuth
	Options    dockerengine.BuildOptions
	Script     *dockerengine.ScriptContainerInput
	Timeout    time.Duration
}

func (d Definition) validImageDestination() bool {
	return d.LocalImage == "" || (d.Script == nil && d.Dockerfile != "" && d.Image == "" &&
		d.Registry == (dockerengine.RegistryAuth{}) && dockerengine.IsEDOLocalImage(d.LocalImage))
}

type Work struct {
	Definition
	Directory       string
	OutputDirectory string
	CacheDirectory  string
	Out, Err        io.Writer
	Start           func(string) error
	Checkout        func(context.Context, []string) (*repository.AgentSource, *repository.CheckoutLease, error)
}

type Result struct {
	AgentID string `json:"-"`
	Image   dockerengine.BuiltImage
	Script  dockerengine.ScriptContainerResult
	Failed  bool
}
type task struct {
	Work
	ctx                          context.Context
	project, platform, id, owner string
	assigned, missingSince       time.Time
	started                      bool
	done                         chan Result
	ioMu                         sync.Mutex
	closed                       bool
	logSequence                  int64
}

func (h *Hub) Execute(ctx context.Context, project string, w Work) (Result, error) {
	if w.Timeout <= 0 || w.Start == nil || w.Source != nil || !w.validImageDestination() {
		return Result{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, w.Timeout)
	defer cancel()
	j := &task{ctx: ctx, project: project, id: uuid.NewString(), Work: w, done: make(chan Result, 1), platform: w.Options.Platform}
	if script := w.Script; script != nil {
		input := *script
		j.platform = input.Platform
		j.Directory, j.OutputDirectory, j.CacheDirectory = input.SourceDirectory, input.OutputDirectory, input.CacheOutputDirectory
		j.Out, j.Err = input.Stdout, input.Stderr
		input.Stdout, input.Stderr = nil, nil
		input.SourceDirectory, input.OutputDirectory, input.CacheOutputDirectory = "", "", ""
		j.Script = &input
	}
	if (j.Directory == "") != (j.Checkout != nil) || (j.platform != "" && j.platform != "linux/amd64" && j.platform != "linux/arm64") ||
		j.Checkout != nil && j.CacheDirectory != "" || j.Cache != nil && (j.Checkout == nil || j.Script == nil) {
		return Result{}, ErrInvalid
	}
	h.saveMu.Lock()
	h.mu.Lock()
	enabled := h.required || h.cfg.Projects[project]
	if enabled {
		h.jobs[j.id] = j
		h.queue = append(h.queue, j)
		h.signal()
	}
	h.mu.Unlock()
	h.saveMu.Unlock()
	if !enabled {
		return Result{}, ErrUnavailable
	}
	finished := false
	defer func() {
		var stop *stoppingTask
		h.mu.Lock()
		wait := time.Duration(h.cfg.Offline) * time.Second
		delete(h.jobs, j.id)
		if j.owner != "" {
			m := h.runtime[j.owner]
			m.active--
			if j.started && !finished {
				if m.stopping == nil {
					m.stopping = make(map[string]*stoppingTask)
				}
				stop = &stoppingTask{done: make(chan struct{})}
				m.stopping[j.id] = stop
			}
		} else if i := slices.Index(h.queue, j); i >= 0 {
			h.queue = slices.Delete(h.queue, i, i+1)
		}
		h.signal()
		h.mu.Unlock()
		// 等读写请求结束，再允许上游关闭日志、清理工作区。
		j.ioMu.Lock()
		j.closed = true
		j.ioMu.Unlock()
		if stop != nil {
			// 断线时有界等待，名额仍保留至该构建机重新上报。
			select {
			case <-stop.done:
			case <-time.After(wait):
				h.logger.Warn("等待构建机确认停止超时，继续保留并发名额", "operation", "build_agent_stop", "agent_id", j.owner, "task_id", j.id)
			}
		}
	}()
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case r, reported := <-j.done:
		finished = true
		if !reported {
			h.logger.ErrorContext(ctx, "构建机已停止上报已领取任务", "operation", "agent_task_missing", "agent_id", j.owner, "task_id", j.id, "err", ErrInterrupted)
			return Result{}, ErrInterrupted
		}
		if r.Failed {
			return r, ErrFailed
		}
		return r, nil
	}
}

func (h *Hub) assigned(id, key string, begin bool) (*task, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	j := h.jobs[key]
	if j == nil || j.owner != id || j.ctx.Err() != nil || j.started == begin {
		return nil, "", ErrUnavailable
	}
	for _, n := range h.cfg.Nodes {
		if n.ID != id || n.Project != j.project {
			continue
		}
		if begin {
			if !n.Enabled || !h.runtime[id].Ready || h.now().Sub(j.assigned) >= time.Duration(h.cfg.Offline)*time.Second || !h.runtime[id].online(h.now(), h.cfg.Timing) {
				return nil, "", ErrUnavailable
			}
			m := h.runtime[id]
			if m.busy() > m.limit(n.Node) || !j.supportedBy(m) ||
				j.platform != "" && j.platform != m.Platform && !j.crossBuild() {
				// 分配与下载之间可能发生降载或缩容，未开始的任务退回队列。
				m.active--
				j.owner = ""
				h.queue = append(h.queue, j)
				h.signal()
				return nil, "", ErrUnavailable
			}
			j.started = true
		}
		return j, n.Name, nil
	}
	return nil, "", ErrUnavailable
}
