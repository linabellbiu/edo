package buildagent

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/client"

	"edo/internal/config"
	"edo/internal/dockerengine"
)

func TestAgentReconcileInterruptedTask(t *testing.T) {
	h := newTestHub(t)
	id := h.authenticate(modify(t, h, "add", "", Update{Name: "worker", Capacity: 1}))
	now := time.Now()
	h.now = func() time.Time { return now }
	job := &task{ctx: t.Context(), project: project, id: "running", owner: id, started: true, done: make(chan Result, 1)}
	h.jobs[job.id] = job
	h.runtime[id].active = 1
	beat := func(running int, ids ...string) {
		t.Helper()
		if _, err := h.beat(id, heartbeat{Metrics: Metrics{Ready: true, Platform: "linux/arm64", Running: running}, Tasks: ids}); err != nil {
			t.Fatal(err)
		}
	}
	beat(0)
	now = now.Add(time.Minute)
	beat(1, job.id)
	if job.closed || h.View(project).Nodes[0].Active != 1 {
		t.Fatal("延迟心跳与短时断线不应结束仍在执行的任务")
	}
	beat(0)
	now = now.Add(time.Minute)
	beat(1)
	beat(0)
	if job.closed {
		t.Fatal("不完整的上报不应作为任务丢失证据")
	}
	now = now.Add(time.Duration(h.cfg.Offline) * time.Second)
	job.ioMu.Lock()
	beat(0)
	job.ioMu.Unlock()
	if job.closed {
		t.Fatal("任务传输中不能确认任务丢失")
	}
	beat(0)
	beat(0)
	if !job.closed {
		t.Fatal("完整心跳持续缺少已领取的任务，应结束等待")
	}
}

// 任务已经下发时重启构建机，必须在超时前明确失败，不能在重连后重复执行。
func TestAgentDockerRestartDuringBuild(t *testing.T) {
	host := os.Getenv("EDO_TEST_AGENT_DOCKER_HOST")
	if host == "" {
		t.Skip("请指定隔离的本机测试引擎")
	}
	h := newTestHub(t)
	token := modify(t, h, "add", "", Update{Name: "restart", Capacity: 1, LoadLimit: new(100)})
	modify(t, h, "settings", "", Update{Timing: Timing{Wait: 1, Heartbeat: 1, Offline: 3}})
	srv := httptest.NewServer(h)
	defer srv.Close()
	engine := dockerengine.NewService(nil, nil, config.Runtime{DockerBuilderHost: host, ConnectTimeout: 3 * time.Second, RequestTimeout: 5 * time.Second})
	api, err := engine.BuilderClient()
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	launch := func() func() {
		a := &agent{base: srv.URL + "/", client: srv.Client(), token: token, logger: slog.Default(), engine: engine, tasks: map[string]context.CancelFunc{}}
		session, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); a.loop(session) }()
		return func() { stop(); <-done }
	}
	stop := launch()
	defer stop()
	batch := uuid.NewString()
	var starts atomic.Int32
	submit := func(command string) <-chan error {
		finished := make(chan error, 1)
		input := &dockerengine.ScriptContainerInput{
			Image: "alpine:3.22", WorkingDirectory: ".", SourceDirectory: t.TempDir(),
			Timeout: time.Minute, Script: command, Labels: map[string]string{"test.batch": batch},
		}
		go func() {
			_, err := h.Execute(ctx, project, Work{Definition: Definition{Script: input, Timeout: time.Minute}, Start: func(string) error { starts.Add(1); return nil }})
			finished <- err
		}()
		return finished
	}
	running := func() int {
		result, err := api.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{"label": {"test.batch=" + batch: true}}})
		if err != nil {
			t.Fatal(err)
		}
		return len(result.Items)
	}
	first := submit("sleep 35")
	for running() == 0 {
		select {
		case err := <-first:
			t.Fatalf("构建容器未就绪便结束了任务: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}
	stop()
	if running() != 0 {
		t.Fatal("构建机退出后仍有测试任务在运行")
	}
	stopRestarted := launch()
	defer stopRestarted()
	select {
	case err := <-first:
		if !errors.Is(err, ErrInterrupted) || starts.Load() != 1 || h.View(project).Nodes[0].Active != 0 {
			t.Fatalf("任务未按中断处理: %v, 下发次数 %d, 状态 %+v", err, starts.Load(), h.View(project))
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("构建机重启后仍占用旧任务名额: %+v", h.View(project))
	}
	if err := <-submit("true"); err != nil || starts.Load() != 2 {
		t.Fatalf("重新提交后未恢复构建: %v, 下发次数 %d", err, starts.Load())
	}
}

func TestMachineEffectiveCapacity(t *testing.T) {
	h := newTestHub(t)
	id := h.authenticate(modify(t, h, "add", "", Update{Name: "node", Capacity: 4}))
	for _, tc := range []struct {
		cpu, memory float64
		want        int
	}{{0, 50, 4}, {70, 60, 4}, {75, 5, 3}, {28, 80, 2}, {89, 84, 1}, {90, 0, 0}, {0, 93, 0}, {22, 50, 4}} {
		_, err := h.beat(id, heartbeat{Metrics: Metrics{CPU: tc.cpu, Memory: tc.memory, Platform: "linux/arm64", Ready: true}})
		if err != nil {
			t.Fatal(err)
		}
		h.runtime[id].lastPoll = h.now()
		n := h.View(project).Nodes[0]
		if n.LoadLimit != 90 || n.Capacity != 4 || n.EffectiveCapacity != tc.want {
			t.Fatalf("负载 %+v，上限 %+v", tc, n)
		}
		for i := 0; i <= 4; i++ {
			h.runtime[id].active = i
			if (h.bestForTask(&task{project: project}, h.now()) == id) != (i < tc.want) {
				t.Fatalf("负载 %+v，已占用 %d 时调度错误", tc, i)
			}
		}
		h.runtime[id].active = 0
	}
	modify(t, h, "edit", id, Update{Name: "node", Capacity: 6, LoadLimit: new(60)})
	if n := h.View(project).Nodes[0]; n.EffectiveCapacity != 3 || n.LoadLimit != 60 {
		t.Fatalf("调整未生效 %+v", n)
	}
	modify(t, h, "edit", id, Update{Name: "renamed", Capacity: 5})
	if h.View(project).Nodes[0].LoadLimit != 60 {
		t.Fatal("未提供负载阈值时覆盖了上次设置")
	}
	for _, v := range []int{-1, 0, 101} {
		_, err := h.Mutate(t.Context(), project, "operator", "edit", id, Update{Version: new(h.View(project).Version), Enabled: new(true), Name: "n", Capacity: 2, LoadLimit: &v})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("接受错误上限 %d", v)
		}
	}
}

func TestStopKeepsSlotUntilAgentExit(t *testing.T) {
	h := newTestHub(t)
	id := h.authenticate(modify(t, h, "add", "", Update{Name: "a", Capacity: 1}))
	modify(t, h, "settings", "", Update{})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	metrics := Metrics{Ready: true, Platform: "linux/arm64"}
	if _, err := h.beat(id, heartbeat{Metrics: metrics}); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	result := make(chan error, 1)
	dir := t.TempDir()
	go func() {
		_, err := h.Execute(run, project, Work{Definition: Definition{Timeout: time.Minute}, Directory: dir, Start: func(string) error { return nil }})
		result <- err
	}()
	next, err := h.poll(ctx, id)
	if err != nil || next.Capacity != 1 {
		t.Fatal(next, err)
	}
	if _, _, err = h.assigned(id, next.ID, true); err != nil {
		t.Fatal(err)
	}
	stop()
	for {
		h.mu.Lock()
		draining := h.runtime[id].stopping[next.ID] != nil
		h.mu.Unlock()
		if draining {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	if h.bestForTask(&task{project: project}, h.now()) != "" || h.View(project).Nodes[0].Active != 1 {
		t.Fatal("取消后立即释放了名额")
	}
	// 延迟的旧心跳不应清除已开始任务。
	if _, err = h.beat(id, heartbeat{Metrics: metrics}); err != nil {
		t.Fatal(err)
	}
	metrics.Running = 1
	reply, err := h.beat(id, heartbeat{Metrics: metrics, Tasks: []string{next.ID}})
	if err != nil || len(reply.Cancel) != 1 || reply.Cancel[0] != next.ID || h.View(project).Nodes[0].Active != 1 {
		t.Fatalf("取消计数不正确 %+v %v", reply, err)
	}
	select {
	case <-result:
		t.Fatal("尚未实际退出却结束了流水线")
	default:
	}
	metrics.Running = 0
	if _, err = h.beat(id, heartbeat{Metrics: metrics}); err != nil {
		t.Fatal(err)
	}
	if err = <-result; !errors.Is(err, context.Canceled) || h.View(project).Nodes[0].Active != 0 || h.bestForTask(&task{project: project}, h.now()) != id {
		t.Fatal("退出后未恢复", err)
	}
}

func TestAgentLocalConcurrencyGuard(t *testing.T) {
	a := &agent{tasks: map[string]context.CancelFunc{}, released: make(chan struct{}, 1)}
	ctx := t.Context()
	if !a.acquire(ctx, offer{ID: "one", Capacity: 2}, func() {}) || !a.acquire(ctx, offer{ID: "two", Capacity: 2}, func() {}) {
		t.Fatal("未允许并行任务")
	}
	expired, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if a.acquire(expired, offer{ID: "three", Capacity: 2}, func() {}) {
		t.Fatal("突破本地并发上限")
	}
	a.release("one", false)
	if !a.acquire(ctx, offer{ID: "three", Capacity: 2}, func() {}) {
		t.Fatal("未重新使用空闲名额")
	}
}

// 只对显式指定的独立引擎执行。通过引擎读取真实容器，不能用控制面计数代替。
func TestAgentDockerConcurrencyAndStop(t *testing.T) {
	host := os.Getenv("EDO_TEST_AGENT_DOCKER_HOST")
	if host == "" {
		t.Skip("请指定隔离的本机测试引擎")
	}
	api, err := client.New(client.WithHost(host), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	h := newTestHub(t)
	token := modify(t, h, "add", "", Update{Name: "docker", Capacity: 2, LoadLimit: new(100)})
	id := h.authenticate(token)
	modify(t, h, "settings", "", Update{})
	srv := httptest.NewTLSServer(h)
	defer srv.Close()
	engine := dockerengine.NewService(nil, nil, config.Runtime{DockerBuilderHost: host, ConnectTimeout: 3 * time.Second, RequestTimeout: 5 * time.Second})
	a := &agent{base: srv.URL + "/", client: srv.Client(), token: token, logger: slog.Default(), engine: engine, tasks: map[string]context.CancelFunc{}}
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	done := make(chan struct{})
	go func() { a.loop(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	label := uuid.NewString()
	dir := t.TempDir()
	start := func(parent context.Context, script string) <-chan error {
		result := make(chan error, 1)
		input := &dockerengine.ScriptContainerInput{Image: "alpine:3.22", WorkingDirectory: ".", SourceDirectory: dir, Timeout: time.Minute, Script: script, Labels: map[string]string{"test.batch": label}}
		go func() {
			_, err := h.Execute(parent, project, Work{Definition: Definition{Script: input, Timeout: time.Minute}, Start: func(string) error { return nil }})
			result <- err
		}()
		return result
	}
	running := func() int {
		res, err := api.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{"label": {"test.batch=" + label: true}}})
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Items)
	}
	waitFor := func(want int) {
		deadline := time.Now().Add(15 * time.Second)
		for running() != want {
			if time.Now().After(deadline) {
				t.Fatalf("未观察到 %d 个并行容器 %+v", want, h.View(project))
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	x, y := start(ctx, "sleep 4"), start(ctx, "sleep 4")
	waitFor(2)
	if err = <-x; err != nil {
		t.Fatal(err)
	}
	if err = <-y; err != nil {
		t.Fatal(err)
	}
	t.Log("上限 2，实际同时执行两个容器")
	modify(t, h, "edit", id, Update{Name: "docker", Capacity: 1})
	old, stop := context.WithCancel(ctx)
	defer stop()
	first := start(old, "sleep 35")
	waitFor(1)
	stamp := h.View(project).Nodes[0].LastSeen
	for h.View(project).Nodes[0].LastSeen.Equal(*stamp) {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	second := start(ctx, "sleep 2")
	peak := 0
	for {
		peak = max(peak, running())
		if peak > 1 {
			t.Fatal("取消时旧容器与新容器重叠")
		}
		select {
		case err = <-second:
			if err != nil {
				t.Fatal(err)
			}
			if err = <-first; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if peak != 1 {
				t.Fatal("未采到执行容器")
			}
			t.Log("上限 1，停止后立即提交新任务，实测容器峰值", peak)
			return
		case <-time.After(80 * time.Millisecond):
		}
	}
}
