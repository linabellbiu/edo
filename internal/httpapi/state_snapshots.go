package httpapi

import (
	"reflect"
	"time"

	"edo/internal/access"
	"edo/internal/buildagent"
	"edo/internal/database"
	"edo/internal/systemmetrics"
	"github.com/gin-gonic/gin"
)

// 这些数据源已有本机变更通知，直接复用状态连接的唯一写协程。
// 未订阅时对应通道为 nil，不唤醒、不取样，也不维护逐机器定时器。
type stateSnapshots struct {
	agents                        *buildagent.Hub
	metrics                       *systemmetrics.Service
	project                       string
	send                          func(stateEvent) error
	canReadAgents, canReadMetrics func() bool

	page         buildAgentPage
	pageKey      string
	previous     *buildagent.View
	agentChanges <-chan struct{}
	expiry       *time.Timer
	offline      <-chan time.Time
	samples      <-chan struct{}
}

func newStateSnapshots(c *gin.Context, deps Dependencies, send func(stateEvent) error) *stateSnapshots {
	scope, _ := database.DepartmentScopeFromContext(c.Request.Context())
	return &stateSnapshots{
		agents: deps.BuildAgents, metrics: deps.SystemMetrics, project: scope.ProjectID, send: send,
		canReadAgents:  streamAuthorization(deps, c, access.PermissionConfigRead),
		canReadMetrics: streamAuthorization(deps, c, access.PermissionMonitorRead),
	}
}

func (s *stateSnapshots) stopAgents() {
	if s.expiry != nil {
		s.expiry.Stop()
	}
	s.pageKey, s.previous, s.agentChanges, s.expiry, s.offline = "", nil, nil, nil, nil
}

func (s *stateSnapshots) replace(scope stateScope) error {
	selected := scope["build_agents"]
	if !selected[s.pageKey] || len(selected) != 1 {
		s.stopAgents()
		if s.agents != nil && len(selected) == 1 {
			for key := range selected {
				if page, ok := parseAgentPage(key); ok && s.canReadAgents() {
					s.page, s.pageKey = page, key
					if err := s.readAgents(true); err != nil {
						return err
					}
				}
			}
		}
	}
	if !scope["system_metrics"]["current"] {
		s.samples = nil
	} else if s.metrics != nil && s.samples == nil && s.canReadMetrics() {
		return s.readSample(true)
	}
	return nil
}

func (s *stateSnapshots) readAgents(initial bool) error {
	view, changed, until := s.agents.WatchPage(s.project, s.page.offset, s.page.limit)
	s.agentChanges = changed
	if s.expiry != nil {
		s.expiry.Stop()
	}
	s.offline = nil
	if until > 0 {
		if s.expiry == nil {
			s.expiry = time.NewTimer(until)
		} else {
			s.expiry.Reset(until)
		}
		s.offline = s.expiry.C
	}
	if s.previous != nil && reflect.DeepEqual(*s.previous, view) {
		return nil
	}
	if !initial && !s.canReadAgents() {
		s.stopAgents()
		return nil
	}
	s.previous = &view
	return s.send(stateEvent{Type: "snapshot", Resource: "build_agents", ID: s.pageKey, Data: view})
}

func (s *stateSnapshots) readSample(initial bool) error {
	sample, changed := s.metrics.WatchSample()
	s.samples = changed
	if sample == nil {
		return nil
	}
	if !initial && !s.canReadMetrics() {
		s.samples = nil
		return nil
	}
	return s.send(stateEvent{Type: "snapshot", Resource: "system_metrics", ID: "current", Data: sample})
}
