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
	"edo/internal/dockerengine"
	"edo/internal/model"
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
	Endpoints map[string]Endpoints `json:"endpoints,omitempty"`
	Images    map[string]string    `json:"images,omitempty"`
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
	Endpoints      Endpoints `json:"endpoints"`
	WorkspaceImage string    `json:"workspace_image"`
	Required       bool      `json:"required"`
	Timing
	Version int      `json:"version"`
	Enabled bool     `json:"enabled"`
	Nodes   []Status `json:"nodes"`
	Queued  int      `json:"queued"`
}
type Update struct {
	Endpoints      *Endpoints `json:"endpoints"`
	LoadLimit      *int       `json:"load_limit"`
	WorkspaceImage string     `json:"workspace_image"`
	Timing
	Version  *int   `json:"expected_version"`
	Enabled  *bool  `json:"enabled"`
	Name     string `json:"name"`
	Capacity int    `json:"capacity"`
}

var (
	ErrInvalid     = errors.New("请检查构建机名称、并发数、负载上限和时间设置，离线判定时间须大于心跳间隔")
	ErrBusy        = errors.New("当前仍有任务，请等待结束后再移除构建机或切换执行方式")
	ErrImage       = errors.New("请为自定义构建填写带固定版本或摘要的工具链镜像")
	ErrPause       = errors.New("请先暂停构建机，再移除")
	ErrMissing     = errors.New("构建机不存在或不属于当前项目")
	ErrUnavailable = errors.New("构建机任务已失效")
	ErrFailed      = errors.New("构建机执行失败，请检查任务日志")
)

type Hub struct {
	required bool
	service  *configuration.Service
	logger   *slog.Logger
	saveMu   sync.Mutex
	mu       sync.Mutex
	cfg      settings
	version  int
	runtime  map[string]*machine
	jobs     map[string]*task
	queue    []*task
	changed  chan struct{}
	sequence uint64
	now      func() time.Time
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
	// 已保存的地址只用于下次填写，不能依据项目的上次选择撤销其他构建机。
	for project, e := range h.cfg.Endpoints {
		if !validAddress(e.Private, false) {
			e.Private = ""
		}
		if !validAddress(e.Public, false) {
			e.Public = ""
		}
		h.cfg.Endpoints[project] = e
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

func (h *Hub) WorkspaceImage(project string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg.workspaceImage(project)
}
func (s settings) workspaceImage(project string) string {
	if image := s.Images[project]; image != "" {
		return image
	}
	return model.DefaultRuntimeImage
}
func (h *Hub) View(project string) View {
	h.mu.Lock()
	defer h.mu.Unlock()
	v := View{Endpoints: h.cfg.Endpoints[project], WorkspaceImage: h.cfg.workspaceImage(project), Timing: h.cfg.Timing, Version: h.version, Required: h.required, Enabled: h.required || h.cfg.Projects[project], Nodes: []Status{}}
	for _, n := range h.cfg.Nodes {
		if n.Project != project {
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

// Mutate 由系统设置的 RBAC 入口调用。操作和项目由路由及已授权的上下文确定。
func (h *Hub) Mutate(ctx context.Context, project, actor, op, id string, u Update) ([]AccessToken, error) {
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
	cfg := settings{Endpoints: maps.Clone(h.cfg.Endpoints), Images: maps.Clone(h.cfg.Images), Timing: h.cfg.Timing, Projects: maps.Clone(h.cfg.Projects), Nodes: slices.Clone(h.cfg.Nodes)}
	index := slices.IndexFunc(cfg.Nodes, func(n registration) bool { return n.Project == project && n.ID == id })
	busy := false
	for _, j := range h.jobs {
		if j.project == project && (op == "settings" || j.owner == id) {
			busy = true
			break
		}
	}
	for _, n := range cfg.Nodes {
		if n.Project == project && (op == "settings" || id == n.ID) && h.runtime[n.ID].busy() > 0 {
			busy = true
			break
		}
	}
	h.mu.Unlock()
	var tokens []AccessToken
	switch op {
	case "settings":
		if !u.Timing.valid() || u.Enabled == nil {
			return nil, ErrInvalid
		}
		if h.required && !*u.Enabled {
			return nil, ErrInvalid
		}
		if busy && !h.required && *u.Enabled != cfg.Projects[project] {
			return nil, ErrBusy
		}
		if image := strings.TrimSpace(u.WorkspaceImage); image != "" {
			if !dockerengine.ValidRuntimeImage(image) {
				return nil, ErrImage
			}
			if cfg.Images == nil {
				cfg.Images = map[string]string{}
			}
			cfg.Images[project] = image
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
			var err error
			tokens, err = issueTokens(id, u.Endpoints)
			if err != nil {
				return nil, err
			}
			if u.Endpoints != nil {
				if cfg.Endpoints == nil {
					cfg.Endpoints = map[string]Endpoints{}
				}
				var saved Endpoints
				for _, option := range tokens {
					if option.Network == "private" {
						saved.Private = option.URL
					} else {
						saved.Public = option.URL
					}
				}
				cfg.Endpoints[project] = saved
			}
			n := registration{Project: project, Hash: tokenHash(tokens[0].Token)}
			if len(tokens) > 1 {
				n.SecondHash = tokenHash(tokens[1].Token)
			}
			index = len(cfg.Nodes)
			cfg.Nodes = append(cfg.Nodes, n)
		} else if index < 0 {
			return nil, ErrMissing
		}
		limit := cfg.Nodes[index].LoadLimit
		if u.LoadLimit != nil {
			limit = *u.LoadLimit
		} else if limit == 0 {
			limit = defaultLoadLimit
		}
		cfg.Nodes[index].Node = Node{ID: id, Name: name, Capacity: u.Capacity, LoadLimit: limit, Enabled: *u.Enabled}
	case "remove":
		if index < 0 {
			return nil, ErrMissing
		}
		if busy {
			return nil, ErrBusy
		}
		if cfg.Nodes[index].Enabled {
			return nil, ErrPause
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
	v, err := h.service.SaveBuildAgentConfig(ctx, actor, string(data), *u.Version)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg, h.version = cfg, v
	switch op {
	case "add":
		h.runtime[id] = &machine{}
	case "remove":
		delete(h.runtime, id)
	}
	h.signal()
	return tokens, nil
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
