package httpapi

import (
	"net/http"
	"reflect"
	"time"

	"edo/internal/access"
	"edo/internal/buildagent"
	"edo/internal/database"
	"edo/internal/systemmetrics"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func streamMetrics(deps Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.SystemMetrics == nil {
			deps.Logger.Warn("系统监控尚未就绪", "operation", "stream_metrics")
			writeError(c, http.StatusServiceUnavailable, "metrics_unavailable", "监控数据暂不可用")
			return
		}
		streamSnapshot(c, deps, access.PermissionMonitorRead, func() (*systemmetrics.Snapshot, <-chan struct{}, time.Duration) {
			sample, changed := deps.SystemMetrics.WatchSample()
			return sample, changed, 0
		})
	}
}

func streamBuildAgents(deps Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, ok := agentPage(c, deps)
		if !ok {
			return
		}
		if page.limit == 0 {
			page.limit = 10
		}
		scope, _ := database.DepartmentScopeFromContext(c.Request.Context())
		streamSnapshot(c, deps, access.PermissionConfigRead, func() (buildagent.View, <-chan struct{}, time.Duration) {
			return deps.BuildAgents.WatchPage(scope.ProjectID, page.offset, page.limit)
		})
	}
}

// 节点本地的只读快照直接推送。只有新样本、运行状态变化或心跳过期才重新取值。
// 订阅者各自保留最后发出的快照，其他项目的构建机活动不会触发下行消息。
func streamSnapshot[T any](c *gin.Context, deps Dependencies, permission string, read func() (T, <-chan struct{}, time.Duration)) {
	logger := deps.Logger.With("operation", "stream_snapshot", "path", c.FullPath(), "request_id", requestIDFrom(c))
	if !requestedSocketProtocol(c.Request, stateSubprotocol) {
		logger.Warn("快照连接协议无效")
		writeError(c, http.StatusBadRequest, "invalid_state_protocol", "状态连接参数无效")
		return
	}
	upgrader := websocket.Upgrader{HandshakeTimeout: 10 * time.Second, Subprotocols: []string{stateSubprotocol}}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		logger.Warn("快照连接握手失败", "err", err)
		return
	}
	defer conn.Close()
	done := readSocketControl(conn, logger)
	defer closeSocketNormally(conn, done)
	authorized := streamAuthorization(deps, c, permission)
	send := func(event any) bool {
		if !authorized() {
			closeSocketPolicy(conn)
			return false
		}
		err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err == nil {
			err = conn.WriteJSON(event)
		}
		if err != nil {
			logger.Warn("推送快照失败", "err", err)
		}
		return err == nil
	}

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	var last T
	var first = true
	for {
		value, changed, timeout := read()
		var expiry <-chan time.Time
		if timeout > 0 {
			expiry = time.After(timeout)
		}
		if first || !reflect.DeepEqual(last, value) {
			if !send(gin.H{"type": "snapshot", "data": value}) {
				return
			}
			last, first = value, false
		}
	wait:
		for {
			select {
			case <-c.Request.Context().Done():
				return
			case <-done:
				return
			case <-changed:
				break wait
			case <-expiry:
				break wait
			case <-heartbeat.C:
				if !send(stateEvent{Type: "heartbeat"}) {
					return
				}
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					logger.Warn("发送快照心跳失败", "err", err)
					return
				}
			}
		}
	}
}
