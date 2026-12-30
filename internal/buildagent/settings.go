// Package buildagent 负责内网构建机的登记、调度和执行协议。控制面只保留一个调度实例。
package buildagent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"edo/internal/configuration"
)

type Timing struct {
	Wait      int `json:"wait_seconds"`
	Heartbeat int `json:"heartbeat_seconds"`
	Offline   int `json:"offline_seconds"`
}

func DefaultTiming() Timing { return Timing{Wait: 5, Heartbeat: 5, Offline: 10} }

func (t Timing) valid() bool {
	return t.Wait >= 1 && t.Wait <= 60 && t.Heartbeat >= 1 && t.Heartbeat <= 60 && t.Offline > t.Heartbeat && t.Offline <= 600
}

const (
	defaultLoadLimit = 90
	maxCapacity      = 32
)

type Node struct {
	Network   string `json:"network,omitempty"`
	LoadLimit int    `json:"load_limit"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Capacity  int    `json:"capacity"`
	Enabled   bool   `json:"enabled"`
}

type registration struct {
	Node
	Project    string `json:"project"`
	Hash       string `json:"hash"`
	SecondHash string `json:"second_hash,omitempty"`
}
type settings struct {
	Timing
	Projects map[string]bool `json:"projects"`
	Nodes    []registration  `json:"nodes"`
}
type Status struct {
	EffectiveCapacity int `json:"effective_capacity"`
	Node
	Metrics
	LastSeen *time.Time `json:"last_seen,omitempty"`
	Online   bool       `json:"online"`
	Active   int        `json:"active"`
}
type View struct {
	Required bool `json:"required"`
	Timing
	Version int      `json:"version"`
	Enabled bool     `json:"enabled"`
	Total   int      `json:"total"`
	Nodes   []Status `json:"nodes"`
	Queued  int      `json:"queued"`
}
type Update struct {
	Network   string          `json:"network"`
	Endpoints json.RawMessage `json:"endpoints"` // 拒绝旧页面提交地址，避免误创建构建机。
	LoadLimit *int            `json:"load_limit"`
	Timing
	Version  *int   `json:"expected_version"`
	Enabled  *bool  `json:"enabled"`
	Name     string `json:"name"`
	Capacity int    `json:"capacity"`
}

var (
	ErrInvalid     = errors.New("请检查构建机名称、并发数、负载上限和时间设置，离线判定时间须大于心跳间隔")
	ErrBusy        = errors.New("当前仍有任务，请等待结束后再删除构建机或切换执行方式")
	ErrMissing     = errors.New("构建机不存在或不属于当前项目")
	ErrUnavailable = errors.New("构建机任务已失效")
	ErrFailed      = errors.New("构建机执行失败，请检查任务日志")
	ErrInterrupted = errors.New("构建机已不再执行该任务，未收到执行结果，请核对后手动重试")
)

type Hub struct {
	required    bool
	service     *configuration.Service
	logger      *slog.Logger
	saveMu      sync.Mutex
	mu          sync.Mutex
	cfg         settings
	version     int
	runtime     map[string]*machine
	jobs        map[string]*task
	queue       []*task
	changed     chan struct{}
	viewChanged chan struct{}
	sequence    uint64
	now         func() time.Time
}

func New(ctx context.Context, service *configuration.Service, logger *slog.Logger, required bool) (*Hub, error) {
	h := &Hub{required: required, service: service, logger: logger, now: time.Now, runtime: map[string]*machine{}, jobs: map[string]*task{}, changed: make(chan struct{}), cfg: settings{Timing: DefaultTiming(), Projects: map[string]bool{}}}
	raw, v, err := service.BuildAgentConfig(ctx)
	if err != nil {
		return nil, err
	}
	if v != 0 {
		if err = json.Unmarshal([]byte(raw), &h.cfg); err != nil {
			return nil, err
		}
		if !h.cfg.Timing.valid() || h.cfg.Projects == nil {
			return nil, ErrInvalid
		}
		h.version = v
	}
	for i := range h.cfg.Nodes {
		n := &h.cfg.Nodes[i]
		if n.LoadLimit == 0 {
			n.LoadLimit = defaultLoadLimit
		}
		h.runtime[n.ID] = &machine{}
	}
	return h, nil
}

func (h *Hub) Required() bool { return h != nil && h.required }

func (h *Hub) Enabled(project string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.required || h.cfg.Projects[project]
}

func (h *Hub) View(project string) View {
	return h.ViewPage(project, 0, 0)
}

func (h *Hub) ViewPage(project string, offset, limit int) View {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.viewLocked(project, offset, limit)
}

// 在同一把锁内读取并订阅。只为本页构建运行状态并计算下一次离线时间。
func (h *Hub) WatchPage(project string, offset, limit int) (View, <-chan struct{}, time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.viewChanged == nil {
		h.viewChanged = make(chan struct{})
	}
	view := h.viewLocked(project, offset, limit)
	var until time.Duration
	now := h.now()
	for _, n := range view.Nodes {
		if n.Online {
			left := max(time.Nanosecond, n.LastSeen.Add(time.Duration(view.Offline)*time.Second).Sub(now))
			if until == 0 || left < until {
				until = left
			}
		}
	}
	return view, h.viewChanged, until
}

func (h *Hub) viewLocked(project string, offset, limit int) View {
	v := View{Timing: h.cfg.Timing, Version: h.version, Required: h.required, Enabled: h.required || h.cfg.Projects[project], Nodes: []Status{}}
	for _, n := range h.cfg.Nodes {
		if n.Project != project {
			continue
		}
		v.Total++
		if v.Total <= offset || limit > 0 && len(v.Nodes) >= limit {
			continue
		}
		m := h.runtime[n.ID]
		s := Status{Node: n.Node, Metrics: m.Metrics, Online: m.online(h.now(), h.cfg.Timing), Active: m.busy()}
		if s.Online && n.Enabled && m.Ready {
			s.EffectiveCapacity = m.limit(n.Node)
		}
		if !m.last.IsZero() {
			last := m.last
			s.LastSeen = &last
		}
		v.Nodes = append(v.Nodes, s)
	}
	for _, j := range h.queue {
		if j.project == project {
			v.Queued++
		}
	}
	return v
}

// 调用方持有 h.mu。切换执行方式检查整个项目，删除只检查目标构建机。
func (h *Hub) busyLocked(project, id string) bool {
	for _, j := range h.jobs {
		if j.project == project && (id == "" || j.owner == id) {
			return true
		}
	}
	for _, n := range h.cfg.Nodes {
		if n.Project == project && (id == "" || n.ID == id) && h.runtime[n.ID].busy() > 0 {
			return true
		}
	}
	return false
}

// Mutate 由系统设置的 RBAC 入口调用。操作和项目由路由及已授权的上下文确定。
func (h *Hub) Mutate(ctx context.Context, project, actor, op, id string, u Update) (*AccessToken, error) {
	if project == "" || actor == "" || u.Version == nil {
		return nil, ErrInvalid
	}
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	h.mu.Lock()
	if *u.Version != h.version {
		h.mu.Unlock()
		return nil, configuration.ErrVersionConflict
	}
	cfg := settings{Timing: h.cfg.Timing, Projects: maps.Clone(h.cfg.Projects), Nodes: slices.Clone(h.cfg.Nodes)}
	index := slices.IndexFunc(cfg.Nodes, func(n registration) bool { return n.Project == project && n.ID == id })
	projectBusy := op == "settings" && h.busyLocked(project, "")
	h.mu.Unlock()
	var token *AccessToken
	switch op {
	case "settings":
		if !u.Timing.valid() || u.Enabled == nil {
			return nil, ErrInvalid
		}
		if h.required && !*u.Enabled {
			return nil, ErrInvalid
		}
		if !h.required && *u.Enabled != cfg.Projects[project] && projectBusy {
			return nil, ErrBusy
		}
		cfg.Timing = u.Timing
		if h.required {
			break
		}
		if *u.Enabled {
			cfg.Projects[project] = true
		} else {
			delete(cfg.Projects, project)
		}
	case "add", "edit":
		name := strings.TrimSpace(u.Name)
		if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 || u.Capacity < 1 || u.Capacity > maxCapacity || u.Enabled == nil || (u.LoadLimit != nil && (*u.LoadLimit < 1 || *u.LoadLimit > 100)) {
			return nil, ErrInvalid
		}
		for _, n := range cfg.Nodes {
			if n.Project == project && n.ID != id && strings.EqualFold(n.Name, name) {
				return nil, ErrInvalid
			}
		}
		if op == "add" {
			if len(cfg.Nodes) >= 128 {
				return nil, ErrInvalid
			}
			id = uuid.NewString()
			if len(u.Endpoints) != 0 {
				return nil, ErrNetwork
			}
			if u.Network == "" {
				u.Network = privateNetwork
			}
			if u.Network != privateNetwork && u.Network != publicNetwork {
				return nil, ErrNetwork
			}
			token = issueToken(id, u.Network)
			index = len(cfg.Nodes)
			cfg.Nodes = append(cfg.Nodes, registration{Node: Node{Network: u.Network}, Project: project, Hash: tokenHash(token.Token)})
		} else if index < 0 {
			return nil, ErrMissing
		} else if len(u.Endpoints) != 0 || (u.Network != "" && u.Network != cfg.Nodes[index].Network) {
			return nil, ErrNetwork
		}
		limit := cfg.Nodes[index].LoadLimit
		if u.LoadLimit != nil {
			limit = *u.LoadLimit
		} else if limit == 0 {
			limit = defaultLoadLimit
		}
		cfg.Nodes[index].Node = Node{Network: cfg.Nodes[index].Network, ID: id, Name: name, Capacity: u.Capacity, LoadLimit: limit, Enabled: *u.Enabled}
	case "remove":
		if index < 0 {
			return nil, ErrMissing
		}
		cfg.Nodes = slices.Delete(cfg.Nodes, index, index+1)
	default:
		return nil, ErrInvalid
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if len(data) > 60000 {
		return nil, ErrInvalid
	}
	if op == "remove" {
		// 与调度共用临界区，避免校验空闲后、配置落库前又分配任务。
		h.mu.Lock()
		if h.busyLocked(project, id) {
			h.mu.Unlock()
			return nil, ErrBusy
		}
		h.runtime[id].removing = true
		h.mu.Unlock()
	}
	v, err := h.service.SaveBuildAgentConfig(ctx, actor, string(data), *u.Version)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		if op == "remove" {
			h.runtime[id].removing = false
			h.signal()
		}
		return nil, err
	}
	h.cfg, h.version = cfg, v
	switch op {
	case "add":
		h.runtime[id] = &machine{}
	case "remove":
		delete(h.runtime, id)
	}
	h.signal()
	return token, nil
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (h *Hub) authenticate(token string) string {
	id, rest, ok := strings.Cut(token, ".")
	if !ok || len(token) > maxTokenBytes {
		return ""
	}
	digest := tokenHash(token)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range h.cfg.Nodes {
		if n.ID != id {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(n.Hash), []byte(digest))|subtle.ConstantTimeCompare([]byte(n.SecondHash), []byte(digest)) == 1 {
			// 对已签发的令牌也核对其绑定地址，旧版构建机不能继续使用被禁用的入口。
			if encoded, ok := strings.CutPrefix(rest, "v1."); ok {
				address, _, _ := strings.Cut(encoded, ".")
				if _, err := decodeAddress(address); err != nil {
					return ""
				}
			}
			return id
		}
	}
	return ""
}
