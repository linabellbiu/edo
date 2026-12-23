package buildagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/config"
	"edo/internal/configuration"
	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"
	"edo/internal/repository"
	"edo/internal/testutil"
)

const project = "00000000-0000-4000-8000-000000000111"

func newTestHub(t *testing.T) *Hub {
	t.Helper()
	db, err := testutil.OpenDatabase(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close(db) })
	if err = database.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	h, err := New(t.Context(), configuration.NewService(db, nil), slog.Default(), false)
	if err != nil {
		t.Fatal(err)
	}
	return h
}
func modify(t *testing.T, h *Hub, action, id string, u Update) string {
	t.Helper()
	v := h.View(project).Version
	u.Version = &v
	if u.Enabled == nil {
		u.Enabled = new(true)
	}
	if u.Timing == (Timing{}) {
		u.Timing = DefaultTiming()
	}
	issued, err := h.Mutate(t.Context(), project, uuid.NewString(), action, id, u)
	if err != nil {
		t.Fatal(err)
	}
	if issued == nil {
		return ""
	}
	return issued.Token
}
func TestAgentSettingsIsolation(t *testing.T) {
	h := newTestHub(t)
	if h.View(project).Timing != (Timing{5, 5, 10}) || h.Enabled(project) {
		t.Fatal("初始值异常")
	}
	token := modify(t, h, "add", "", Update{Name: "arm", Capacity: 2})
	id := h.authenticate(token)
	if id == "" || h.authenticate(token+"x") != "" || len(h.View("other").Nodes) != 0 {
		t.Fatal("身份或项目隔离失败")
	}
	if _, err := h.Mutate(t.Context(), "other", uuid.NewString(), "remove", id, Update{Version: new(1)}); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, err := h.Mutate(t.Context(), project, uuid.NewString(), "settings", "", Update{Version: new(1), Timing: Timing{5, 5, 5}, Enabled: new(true)}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := h.Mutate(t.Context(), project, uuid.NewString(), "settings", "", Update{Version: new(0), Timing: DefaultTiming(), Enabled: new(true)}); !errors.Is(err, configuration.ErrVersionConflict) {
		t.Fatal(err)
	}
	modify(t, h, "settings", "", Update{Timing: Timing{30, 3, 9}})
	raw, _, err := h.service.BuildAgentConfig(t.Context())
	if err != nil || strings.Contains(raw, token) {
		t.Fatal("不应保存明文令牌", err)
	}
	body, _ := json.Marshal(h.View(project))
	if bytes.Contains(body, []byte("hash")) || bytes.Contains(body, []byte(token)) {
		t.Fatal("状态信息泄露凭据")
	}
	if rows, err := h.service.List(t.Context(), "", ""); err != nil || len(rows) != 0 {
		t.Fatal("内部设置可见", err)
	}
	again, err := New(t.Context(), h.service, slog.Default(), false)
	if err != nil || again.authenticate(token) != id || !again.Enabled(project) || again.Enabled("other") || again.View(project).Timing != (Timing{30, 3, 9}) {
		t.Fatal("重启后未恢复设置", err)
	}
	modify(t, again, "edit", id, Update{Name: "arm", Capacity: 1, Enabled: new(false)})
	modify(t, again, "remove", id, Update{})
	if again.authenticate(token) != "" {
		t.Fatal("删除后令牌未撤销")
	}
}

func TestAgentSettingsIgnoreLegacyImagesAndKeepRegistrations(t *testing.T) {
	h := newTestHub(t)
	other := uuid.NewString()
	first := modify(t, h, "add", "", Update{Name: "first", Capacity: 3})
	second, err := h.Mutate(t.Context(), other, uuid.NewString(), "add", "", Update{Version: new(1), Name: "second", Capacity: 2, Enabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	initial := h.cfg
	initial.Projects = map[string]bool{other: true}
	initial.Timing = Timing{Wait: 9, Heartbeat: 6, Offline: 12}
	legacy, err := json.Marshal(struct {
		settings
		Images map[string]string `json:"images"`
	}{initial, map[string]string{project: "node:24", other: "golang:1.26"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.service.SaveBuildAgentConfig(t.Context(), uuid.NewString(), string(legacy), 2); err != nil {
		t.Fatal(err)
	}
	load := func() *Hub {
		t.Helper()
		hub, err := New(t.Context(), h.service, slog.Default(), false)
		if err != nil {
			t.Fatal(err)
		}
		a, b := hub.View(project), hub.View(other)
		if !b.Enabled || a.Timing != initial.Timing || len(a.Nodes) != 1 || len(b.Nodes) != 1 ||
			a.Nodes[0].Name != "first" || b.Nodes[0].Name != "second" ||
			hub.authenticate(first) != a.Nodes[0].ID || hub.authenticate(second.Token) != b.Nodes[0].ID {
			t.Fatal("读取和保存旧设置应保留各项目的构建机、令牌和调度配置")
		}
		return hub
	}
	loaded := load()
	if loaded.Enabled(project) {
		t.Fatal("旧运行镜像不应自动启用独立构建机")
	}
	modify(t, loaded, "settings", "", Update{Timing: initial.Timing})
	raw, _, err := h.service.BuildAgentConfig(t.Context())
	if err != nil || strings.Contains(raw, `"images"`) || !load().Enabled(project) {
		t.Fatal("再次保存后应启用当前项目的独立构建机并清除废弃字段", err)
	}
}

func TestRemoveEnabledAgentProtectsWorkAndRestoresSchedulingOnFailure(t *testing.T) {
	db := testutil.NewDatabase(t)
	h, err := New(t.Context(), configuration.NewService(db, nil), slog.Default(), false)
	if err != nil {
		t.Fatal(err)
	}
	token := modify(t, h, "add", "", Update{Name: "worker", Capacity: 2})
	id := h.authenticate(token)
	remove := func(ctx context.Context) error {
		_, err := h.Mutate(ctx, project, uuid.NewString(), "remove", id, Update{Version: new(1)})
		return err
	}
	beat := heartbeat{Metrics: Metrics{Ready: true, Platform: "linux/arm64", Running: 1}}
	if _, err := h.beat(id, beat); err != nil || !errors.Is(remove(t.Context()), ErrBusy) {
		t.Fatal("心跳报告仍有任务时不可删除", err)
	}
	beat.Running = 0
	if _, err := h.beat(id, beat); err != nil {
		t.Fatal(err)
	}
	j := &task{ctx: t.Context(), project: project, id: "pending"}
	h.jobs[j.id] = j
	h.queue = []*task{j}
	if offer, err := h.poll(t.Context(), id); err != nil || offer.ID != j.id || !errors.Is(remove(t.Context()), ErrBusy) {
		t.Fatal("已预留并发时不可删除", err)
	}
	if _, _, err := h.assigned(id, j.id, true); err != nil || !errors.Is(remove(t.Context()), ErrBusy) {
		t.Fatal("任务执行中不可删除", err)
	}
	delete(h.jobs, j.id)
	m := h.runtime[id]
	m.active--
	m.stopping = map[string]*stoppingTask{j.id: {}}
	if !errors.Is(remove(t.Context()), ErrBusy) {
		t.Fatal("等待任务退出时不可删除")
	}
	delete(m.stopping, j.id)
	// 在写入过程中验证调度器不会把新任务分配给正在删除的机器。
	checked := false
	if err := db.Callback().Update().Before("gorm:update").Register("test:agent_removal", func(tx *gorm.DB) {
		if checked {
			return
		}
		checked = true
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.bestForTask(&task{project: project}, h.now()) != "" {
			t.Error("配置保存期间不能接单")
		}
		tx.AddError(errors.New("模拟配置保存失败"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := remove(t.Context()); err == nil || !checked || h.bestForTask(&task{project: project}, h.now()) != id || h.authenticate(token) != id {
		t.Fatal("保存失败后构建机应可继续接单")
	}
	modify(t, h, "remove", id, Update{})
	again, err := New(t.Context(), h.service, slog.Default(), false)
	if err != nil || again.authenticate(token) != "" || len(again.View(project).Nodes) != 0 {
		t.Fatal("重启后不应恢复已删除的登记", err)
	}
}

func TestLoadPlacementHeartbeatAndClaim(t *testing.T) {
	h := newTestHub(t)
	modify(t, h, "settings", "", Update{})
	high := h.authenticate(modify(t, h, "add", "", Update{Name: "high", Capacity: 2}))
	low := h.authenticate(modify(t, h, "add", "", Update{Name: "low", Capacity: 1}))
	clock := time.Now()
	h.now = func() time.Time { return clock }
	for id, cpu := range map[string]float64{high: 82, low: 12} {
		if _, err := h.beat(id, heartbeat{Metrics: Metrics{CPU: cpu, Memory: 20, Ready: true, Platform: "linux/amd64"}}); err != nil {
			t.Fatal(err)
		}
		h.runtime[id].lastPoll = clock
	}
	if h.bestForTask(&task{project: project}, clock) != low || h.bestForTask(&task{project: project, platform: "linux/arm64"}, clock) != "" || h.bestForTask(&task{project: "other"}, clock) != "" {
		t.Fatal("未按资源和负载选机")
	}
	j := &task{ctx: t.Context(), project: project, id: "one"}
	h.jobs[j.id] = j
	h.queue = []*task{j}
	offer, err := h.poll(t.Context(), low)
	if err != nil || offer.ID != j.id || h.bestForTask(&task{project: project}, clock) != high {
		t.Fatal("预留容量异常", err)
	}
	if _, _, err := h.assigned(high, j.id, true); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, _, err := h.assigned(low, j.id, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.assigned(low, j.id, true); !errors.Is(err, ErrUnavailable) {
		t.Fatal("重复开始")
	}
	clock = clock.Add(10*time.Second - time.Nanosecond)
	if !h.View(project).Nodes[1].Online {
		t.Fatal("提前离线")
	}
	clock = clock.Add(time.Nanosecond)
	if h.View(project).Nodes[1].Online || h.bestForTask(&task{project: project}, clock) != "" {
		t.Fatal("离线时间异常")
	}
	if _, err := h.beat(high, heartbeat{Metrics: h.runtime[high].Metrics}); err != nil {
		t.Fatal(err)
	}
	late := &task{ctx: t.Context(), project: project, id: "late", owner: high, assigned: clock.Add(-11 * time.Second)}
	h.jobs[late.id] = late
	h.runtime[high].active++
	second, err := h.poll(t.Context(), high)
	if err != nil || second.ID != late.id || j.owner != low || h.runtime[low].active != 1 {
		t.Fatal("只允许收回尚未领取的任务", err)
	}
	if _, _, err = h.assigned(low, j.id, false); err != nil {
		t.Fatal("断线后应允许原构建机回传", err)
	}
}

func TestDockerfilePlacementPrefersNativeAndKeepsScriptPlatform(t *testing.T) {
	h := newTestHub(t)
	arm := h.authenticate(modify(t, h, "add", "", Update{Name: "arm", Capacity: 1}))
	amd := h.authenticate(modify(t, h, "add", "", Update{Name: "amd", Capacity: 1}))
	now := h.now()
	for id, metrics := range map[string]Metrics{
		arm: {Ready: true, Platform: "linux/arm64"},
		amd: {Ready: true, Platform: "linux/amd64", CPU: 60},
	} {
		if _, err := h.beat(id, heartbeat{Metrics: metrics, LocalCheckout: true}); err != nil {
			t.Fatal(err)
		}
		h.runtime[id].lastPoll = now
	}
	j := &task{project: project, platform: "linux/amd64", Work: Work{
		Definition: Definition{Dockerfile: "Dockerfile", Image: "registry.invalid/team/demo:v1", Options: dockerengine.BuildOptions{Platform: "linux/amd64"}},
		Checkout: func(context.Context, []string) (*repository.AgentSource, *repository.CheckoutLease, error) {
			return nil, nil, ErrInvalid
		},
	}}
	if h.bestForTask(j, now) != amd {
		t.Fatal("有可用原生构建机时不应跨架构")
	}
	h.runtime[amd].active = 1
	if h.bestForTask(j, now) != arm {
		t.Fatal("原生构建机已满，应允许另一个构建机按目标平台构建")
	}
	h.runtime[arm].localCheckout = false
	if h.bestForTask(j, now) != "" {
		t.Fatal("跨架构构建不得忽略检出能力")
	}
	h.runtime[arm].localCheckout = true
	j.Script = &dockerengine.ScriptContainerInput{Platform: j.platform}
	if h.bestForTask(j, now) != "" {
		t.Fatal("脚本执行环境必须匹配指定架构")
	}
}

func TestLocalImageRequiresCapableAgentUntilStart(t *testing.T) {
	h := newTestHub(t)
	id := h.authenticate(modify(t, h, "add", "", Update{Name: "builder", Capacity: 1}))
	beat := heartbeat{Metrics: Metrics{Ready: true, Platform: "linux/arm64"}}
	if _, err := h.beat(id, beat); err != nil {
		t.Fatal(err)
	}
	h.runtime[id].lastPoll = h.now()
	j := &task{id: "image", ctx: t.Context(), project: project, platform: "linux/amd64", Work: Work{
		Definition: Definition{LocalImage: "edo.local/app:v1", Dockerfile: "Dockerfile", Options: dockerengine.BuildOptions{Platform: "linux/amd64"}},
	}}
	if h.bestForTask(j, h.now()) != "" {
		t.Fatal("未声明本地镜像能力的构建机不能领取任务")
	}
	beat.LocalImages = true
	if _, err := h.beat(id, beat); err != nil {
		t.Fatal(err)
	}
	h.jobs[j.id], h.queue = j, []*task{j}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if next, err := h.poll(ctx, id); err != nil || next.ID != j.id {
		t.Fatal("可用构建机应能跨架构构建本地镜像", next.ID, err)
	}
	h.runtime[id].localImages = false
	if _, _, err := h.assigned(id, j.id, true); !errors.Is(err, ErrUnavailable) || j.owner != "" || len(h.queue) != 1 {
		t.Fatal("开始前失去本地镜像能力应重新排队", err)
	}
}

func TestLocalImageDefinitionAndResultAreBoundToTask(t *testing.T) {
	const ref = "edo.local/app:v1"
	d := Definition{LocalImage: ref, Dockerfile: "Dockerfile"}
	if !d.validImageDestination() {
		t.Fatal("本地镜像目标应可用")
	}
	j := &task{Work: Work{Definition: d}}
	d.Registry.Host = "registry.example.org"
	if d.validImageDestination() {
		t.Fatal("本地镜像构建不能携带仓库认证")
	}
	d.Registry, d.Image = dockerengine.RegistryAuth{}, "registry.example.org/app:v1"
	if d.validImageDestination() {
		t.Fatal("本地和推送目标不能同时存在")
	}
	check := func(image dockerengine.BuiltImage) error {
		t.Helper()
		var frame bytes.Buffer
		if err := writeFrame(&frame, Result{Image: image}); err != nil {
			t.Fatal(err)
		}
		_, err := j.readResult(&frame)
		return err
	}
	image := dockerengine.BuiltImage{ImageRef: ref, ImageID: "sha256:" + strings.Repeat("a", 64)}
	if err := check(image); err != nil {
		t.Fatal(err)
	}
	image.ImageRef = "edo.local/other:v1"
	if !errors.Is(check(image), ErrInvalid) {
		t.Fatal("不能登记其他镜像")
	}
	image.ImageRef, image.ImageID = ref, ""
	if !errors.Is(check(image), ErrInvalid) {
		t.Fatal("缺少实际 Image ID 不得登记制品")
	}
}

func TestDockerfileCrossBuildDispatchPreservesTargetAndFailure(t *testing.T) {
	h := newTestHub(t)
	modify(t, h, "settings", "", Update{})
	id := h.authenticate(modify(t, h, "add", "", Update{Name: "arm", Capacity: 1}))
	if _, err := h.beat(id, heartbeat{Metrics: Metrics{Ready: true, Platform: "linux/arm64"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	work := Work{
		Directory: t.TempDir(), Start: func(string) error { return nil },
		Definition: Definition{Dockerfile: "Dockerfile", Image: "registry.invalid/team/demo:v1", Timeout: time.Minute,
			Options: dockerengine.BuildOptions{Platform: "linux/amd64"}},
	}
	go func() {
		_, err := h.Execute(ctx, project, work)
		done <- err
	}()
	next, err := h.poll(ctx, id)
	if err != nil || next.ID == "" {
		t.Fatalf("AMD64 任务留在队列: %v", err)
	}
	start := httptest.NewRequest(http.MethodPost, "/start", nil)
	start.Header.Set(taskHeader, next.ID)
	reply := httptest.NewRecorder()
	if err := h.handle(reply, start, "start", id); err != nil {
		t.Fatal(err)
	}
	var definition Definition
	if err := readFrame(reply.Body, &definition); err != nil || definition.Options.Platform != "linux/amd64" {
		t.Fatalf("跨架构任务目标被改写: %q err=%v", definition.Options.Platform, err)
	}
	var result bytes.Buffer
	if err := writeFrame(&result, Result{Failed: true}); err != nil {
		t.Fatal(err)
	}
	finish := httptest.NewRequest(http.MethodPost, "/result", &result)
	finish.Header.Set(taskHeader, next.ID)
	if err := h.handle(httptest.NewRecorder(), finish, "result", id); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrFailed) {
		t.Fatalf("Buildx 不能构建时必须保留失败，不能换平台重试: %v", err)
	}
}

func TestLongPollHotSettingsAndCancellation(t *testing.T) {
	h := newTestHub(t)
	id := h.authenticate(modify(t, h, "add", "", Update{Name: "first", Capacity: 2}))
	modify(t, h, "settings", "", Update{Timing: Timing{30, 5, 10}})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	start := time.Now()
	done := make(chan offer, 1)
	go func() { o, _ := h.poll(ctx, id); done <- o }()
	for ctx.Err() == nil {
		h.mu.Lock()
		waiting := h.runtime[id].polling
		h.mu.Unlock()
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	modify(t, h, "settings", "", Update{Timing: Timing{1, 2, 6}})
	reply := <-done
	if reply.Wait != 1 || reply.ID != "" || reply.Heartbeat != 2 || time.Since(start) < 950*time.Millisecond || ctx.Err() != nil {
		t.Fatalf("长轮询热更新异常 %+v", reply)
	}
	b, err := h.beat(id, heartbeat{Metrics: Metrics{Ready: true, Platform: "linux/arm64"}, Tasks: []string{"old"}})
	if err != nil || len(b.Cancel) != 1 || b.Cancel[0] != "old" {
		t.Fatal("取消任务未通知", err)
	}
}

func TestAgentDirectCheckoutReportsAnonymousDenial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("匿名检出不应发送凭据")
		}
		http.Error(w, "private remote diagnostic", http.StatusUnauthorized)
	}))
	defer server.Close()
	git, err := repository.NewAgentGit("")
	if err != nil {
		t.Fatal(err)
	}
	var diagnostic bytes.Buffer
	a := agent{git: git, logger: slog.New(slog.NewTextHandler(&diagnostic, nil)), cacheRoot: t.TempDir()}
	src := repository.AgentSource{
		ProjectID: project, RepositoryID: "repo", CloneURL: server.URL + "/repo.git", AllowInsecureHTTP: true,
		AuthType: model.GitAuthNone, Ref: "refs/heads/main", CommitSHA: strings.Repeat("a", 40), Timeout: 3 * time.Second,
	}
	err = a.checkout(t.Context(), "job", src, filepath.Join(t.TempDir(), "src"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "匿名") || strings.Contains(err.Error(), server.URL) ||
		strings.Contains(diagnostic.String()+err.Error(), "private remote diagnostic") || !strings.Contains(diagnostic.String(), "agent_git_checkout") {
		t.Fatal("构建机应记录检出失败，仅将安全的拒绝原因发给流水线")
	}
}

func TestAgentDirectCheckoutOnlySendsMetadata(t *testing.T) {
	h := newTestHub(t)
	token := modify(t, h, "add", "", Update{Name: "local", Capacity: 1})
	id := h.authenticate(token)
	beat := heartbeat{Metrics: Metrics{Platform: "linux/amd64", Ready: true}}
	if _, err := h.beat(id, beat); err != nil {
		t.Fatal(err)
	}
	h.runtime[id].lastPoll = h.now()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var started, prepared atomic.Bool
	j := &task{ctx: ctx, id: "git", project: project, done: make(chan Result, 1), Work: Work{
		Start: func(name string) error { started.Store(name == "local"); return nil },
		Checkout: func(ctx context.Context, bindings []string) (*repository.AgentSource, *repository.CheckoutLease, error) {
			if !started.Load() || len(bindings) != 1 || bindings[0] != "binding" {
				return nil, nil, ErrInvalid
			}
			prepared.Store(true)
			return &repository.AgentSource{ProjectID: project, RepositoryID: "repo", CloneURL: "https://git.example.org/team/app", CommitSHA: strings.Repeat("a", 40)}, nil, nil
		},
	}}
	if h.bestForTask(j, h.now()) != "" {
		t.Fatal("旧版构建机不能领取直连任务")
	}
	beat.LocalCheckout = true
	if _, err := h.beat(id, beat); err != nil {
		t.Fatal(err)
	}
	h.jobs[j.id] = j
	h.queue = []*task{j}
	next, err := h.poll(ctx, id)
	if err != nil || next.ID != j.id || prepared.Load() {
		t.Fatal("任务应在通过开始校验后再准备检出", err)
	}
	server := httptest.NewTLSServer(h)
	defer server.Close()
	client := agent{client: server.Client(), base: server.URL + "/", token: token}
	body, err := client.post(ctx, "start", j.id, strings.NewReader(`["binding"]`))
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	var d Definition
	if err := readFrame(body, &d); err != nil || d.Source == nil || d.Source.RepositoryID != "repo" || !prepared.Load() {
		t.Fatal("未收到检出元数据", err)
	}
	if n, err := io.Copy(io.Discard, body); err != nil || n != 0 {
		t.Fatal("直连任务仍在传输源码归档", n, err)
	}
}

type brokenSourceStream struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w brokenSourceStream) Write(p []byte) (int, error) {
	// 元数据正常写入，在源码 gzip 包开始传输时模拟 Agent 重启。
	if bytes.HasPrefix(p, []byte{0x1f, 0x8b}) {
		w.cancel()
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func startTransferTask(t *testing.T, directory string) (*Hub, *http.Request, <-chan error) {
	t.Helper()
	h := newTestHub(t)
	token := modify(t, h, "add", "", Update{Name: "builder", Capacity: 1})
	modify(t, h, "settings", "", Update{})
	id := h.authenticate(token)
	if _, err := h.beat(id, heartbeat{Metrics: Metrics{Ready: true, Platform: "linux/arm64"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		_, err := h.Execute(ctx, project, Work{Definition: Definition{Timeout: time.Minute}, Directory: directory, Start: func(string) error { return nil }})
		done <- err
	}()
	next, err := h.poll(ctx, id)
	if err != nil || next.ID == "" {
		t.Fatalf("未分配任务: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/start", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(taskHeader, next.ID)
	req.RemoteAddr = "127.0.0.1:1234"
	return h, req, done
}

func TestAgentSourceTransferDisconnect(t *testing.T) {
	h, req, done := startTransferTask(t, t.TempDir())
	var logs bytes.Buffer
	h.logger = slog.New(slog.NewTextHandler(&logs, nil))
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	w := brokenSourceStream{httptest.NewRecorder(), cancel}
	h.ServeHTTP(w, req.WithContext(ctx))
	if err := <-done; !errors.Is(err, ErrInterrupted) || h.View(project).Nodes[0].Active != 0 {
		t.Fatalf("传输中断后任务未正确结束: %v", err)
	}
	if !strings.Contains(logs.String(), io.ErrClosedPipe.Error()) || !strings.Contains(logs.String(), req.Header.Get(taskHeader)) ||
		strings.Contains(logs.String(), strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")) || strings.Contains(w.Body.String(), io.ErrClosedPipe.Error()) {
		t.Fatal("中断诊断必须保留原始错误和任务标识，不能输出凭据或回传诊断")
	}
}

func TestAgentSourceArchiveFailureIsNotDisconnect(t *testing.T) {
	h, req, done := startTransferTask(t, filepath.Join(t.TempDir(), "missing"))
	h.ServeHTTP(httptest.NewRecorder(), req)
	if err := <-done; !errors.Is(err, ErrFailed) {
		t.Fatalf("读取源码失败被误判为传输中断: %v", err)
	}
}

func TestAgentReportedBuildFailureIsNotDisconnect(t *testing.T) {
	h, req, done := startTransferTask(t, t.TempDir())
	h.ServeHTTP(httptest.NewRecorder(), req)
	var body bytes.Buffer
	if err := writeFrame(&body, Result{Failed: true}); err != nil {
		t.Fatal(err)
	}
	result := httptest.NewRequest(http.MethodPost, "/result", &body)
	result.Header, result.RemoteAddr = req.Header.Clone(), req.RemoteAddr
	h.ServeHTTP(httptest.NewRecorder(), result)
	if err := <-done; !errors.Is(err, ErrFailed) {
		t.Fatalf("构建机明确返回失败时不应误判为传输中断: %v", err)
	}
}

func TestAgentLogSequenceAndResultValidation(t *testing.T) {
	h := newTestHub(t)
	token := modify(t, h, "add", "", Update{Name: "builder", Capacity: 1})
	id := h.authenticate(token)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	j := &task{ctx: ctx, owner: id, id: "job", started: true, project: project, Work: Work{Out: &out, Definition: Definition{Image: "registry.example.org/team/app:v1"}}, done: make(chan Result, 1)}
	h.jobs[j.id] = j
	server := httptest.NewTLSServer(h)
	defer server.Close()
	a := &agent{client: server.Client(), base: server.URL + "/", token: token}
	for range 2 {
		if err := a.exchange(ctx, "log", "job", logChunk{Sequence: 1, Content: []byte("once")}, nil, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.upload(ctx, "job", Result{Image: dockerengine.BuiltImage{ImageRef: "other.example.org/team/app@sha256:" + strings.Repeat("a", 64)}}, ""); !errors.Is(err, ErrUnavailable) {
		t.Fatal("不应接受不同仓库的镜像", err)
	}
	if !(<-j.done).Failed || out.String() != "once" {
		t.Fatal("日志或任务完成状态异常")
	}
}

// 显式指定测试引擎时才创建一次性容器。断开首次日志与结果响应，确认只重传数据。
func TestAgentDockerRoundTrip(t *testing.T) {
	host := os.Getenv("EDO_TEST_AGENT_DOCKER_HOST")
	if host == "" {
		t.Skip("请指定隔离的本机测试引擎")
	}
	h := newTestHub(t)
	token := modify(t, h, "add", "", Update{Name: "docker", Capacity: 2})
	modify(t, h, "settings", "", Update{})
	var starts, logs, results atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "start":
			starts.Add(1)
		case "log":
			if logs.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		case "result":
			if results.Add(1) == 1 {
				io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	engine := dockerengine.NewService(nil, nil, config.Runtime{DockerBuilderHost: host, ConnectTimeout: 3 * time.Second, RequestTimeout: 5 * time.Second})
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	a := &agent{base: srv.URL + "/", client: srv.Client(), token: token, logger: slog.Default(), engine: engine, tasks: map[string]context.CancelFunc{}}
	done := make(chan struct{})
	go func() { a.loop(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "input"), []byte("from-control"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("internal"), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	input := &dockerengine.ScriptContainerInput{Image: "alpine:3.22", WorkingDirectory: ".", SourceDirectory: dir, Timeout: time.Minute, Stdout: &stdout, Stderr: &stderr,
		OutputDirectory: t.TempDir(), ArtifactPath: "output", CachePaths: []string{"deps"}, CacheOutputDirectory: t.TempDir(), ReportPaths: []string{"report"},
		Script: "set -eu\ntest ! -e .git\nmkdir deps\ncp input deps/item\ncat input > output\necho ok > report\necho real-stdout\necho real-stderr >&2"}
	r, err := h.Execute(ctx, project, Work{Definition: Definition{Script: input, Timeout: time.Minute}, Start: func(name string) error {
		if name != "docker" {
			return ErrInvalid
		}
		return nil
	}})
	if err != nil {
		t.Fatalf("构建失败 %v stdout=%s stderr=%s", err, stdout.String(), stderr.String())
	}
	if starts.Load() != 1 || results.Load() != 2 || logs.Load() < 2 || !strings.Contains(stdout.String(), "real-stdout") || !strings.Contains(stderr.String(), "real-stderr") || string(r.Script.Reports["report"]) != "ok\n" {
		t.Fatalf("回传失败 starts=%d results=%d logs=%d %s %s", starts.Load(), results.Load(), logs.Load(), stdout.String(), stderr.String())
	}
	for _, file := range []string{r.Script.ArtifactPath, filepath.Join(r.Script.CachePaths["deps"], "item")} {
		if data, err := os.ReadFile(file); err != nil || string(data) != "from-control" {
			t.Fatalf("制品或依赖缓存不正确 %v", err)
		}
	}
}

func TestWaitingAgentsReceiveDifferentJobsByLoad(t *testing.T) {
	h := newTestHub(t)
	modify(t, h, "settings", "", Update{})
	first := h.authenticate(modify(t, h, "add", "", Update{Name: "first", Capacity: 2}))
	second := h.authenticate(modify(t, h, "add", "", Update{Name: "second", Capacity: 2}))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	type claim struct{ machine, job string }
	replies := make(chan claim, 2)
	for _, id := range []string{first, second} {
		cpu := 45.0
		if id == second {
			cpu = 12
		}
		if _, err := h.beat(id, heartbeat{Metrics: Metrics{Ready: true, Platform: "linux/arm64", CPU: cpu, Memory: 30}}); err != nil {
			t.Fatal(err)
		}
		go func() { next, _ := h.poll(ctx, id); replies <- claim{id, next.ID} }()
		for {
			h.mu.Lock()
			ready := h.runtime[id].polling
			h.mu.Unlock()
			if ready {
				break
			}
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			time.Sleep(time.Millisecond)
		}
	}
	h.mu.Lock()
	for _, key := range []string{"a", "b"} {
		j := &task{ctx: ctx, id: key, project: project}
		h.jobs[key] = j
		h.queue = append(h.queue, j)
	}
	h.signal()
	h.mu.Unlock()
	got := map[string]string{}
	for range 2 {
		r := <-replies
		got[r.job] = r.machine
	}
	if got["a"] != second || got["b"] != first || h.View(project).Queued != 0 {
		t.Fatalf("请求先后顺序影响了分配 %v", got)
	}
}
