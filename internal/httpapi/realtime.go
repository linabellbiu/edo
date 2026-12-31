package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/auth"
	"edo/internal/database"
	"edo/internal/kube"
	"edo/internal/model"
	"edo/internal/realtime"
)

const stateSubprotocol = "edo-state-v1"

var errRequestAuthorizationDenied = errors.New("当前登录或权限已失效")

type stateEvent struct {
	Type      string            `json:"type"`
	Resources []string          `json:"resources,omitempty"`
	Summaries []string          `json:"summaries,omitempty"`
	Resource  string            `json:"resource,omitempty"`
	ID        string            `json:"id,omitempty"`
	Data      any               `json:"data,omitempty"`
	Changes   []realtime.Change `json:"changes,omitempty"`
	Revision  uint64            `json:"revision,omitempty"`
}

// 状态推送与集群目录、连接状态接口共用准入权限，部门范围仍取当前账号。
var clusterListPermissions = append([]string{access.PermissionClusterRead, kubernetesRBACRead, kubernetesRBACManage}, kube.ResourceReadPermissions()...)

// 项目与基础设施独立订阅。每次推送按资源复核读取权限，多个资源共享本批核验。
var statePermissions = map[string][]string{
	"applications": {"application.read"}, "application_sync": {"application.read"},
	"pipeline_runs": {"pipeline_run.read"}, "pipeline_run_list": {"pipeline_run.read"}, "release_plans": {"release_plan.read"},
	"deployments": {access.PermissionDeploymentRead}, "deployment_runtime": {access.PermissionDeploymentRead},
	"deployment_plans": {"deployment_plan.read"}, "artifacts": {"artifact.read"},
	"host_bandwidth": {access.PermissionClusterRead},
	"hosts":          {access.PermissionClusterRead, access.PermissionDeploymentRead}, "host_resources": {access.PermissionClusterRead, access.PermissionDeploymentRead},
	"clusters": clusterListPermissions, "docker_containers": {access.PermissionClusterRead},
	"health": {access.PermissionSystemRead}, "assistant_settings": {access.PermissionAssistantRead},
	"workflows": {"workflow.read"}, "workflow_templates": {"workflow.read"}, "workflow_runtime": {"workflow.read"},
	"application_domains": {"application.read"}, "domain_certificates": {access.PermissionDNSRead},
	"cluster_rbac":      {kubernetesRBACRead, kubernetesRBACManage},
	"cluster_topology":  {"kubernetes.node.read"},
	"k3s_installations": {access.PermissionClusterCreate, "kubernetes.node.create", access.PermissionK3sUninstall},
}

var stateStreamPermissions = append([]string{
	"application.read", "workflow.read", "pipeline_run.read", "release_plan.read", "deployment_plan.read",
	access.PermissionDeploymentRead, "artifact.read", access.PermissionDNSRead, access.PermissionSystemRead,
	"kubernetes.helm.read", "kubernetes.rollout.read", access.PermissionAssistantRead, access.PermissionConfigRead, access.PermissionMonitorRead, access.PermissionClusterCreate, "kubernetes.node.create", access.PermissionK3sUninstall,
}, clusterListPermissions...)

func realtimeMutation(bus *realtime.Bus) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if bus == nil || c.Writer.Status() >= 300 || c.Request.Method == http.MethodGet {
			return
		}
		parts := strings.Split(strings.TrimPrefix(c.FullPath(), "/api/v1/"), "/")
		if len(parts) == 0 {
			return
		}
		resource := strings.ReplaceAll(parts[0], "-", "_")
		id := c.Param("id")
		if c.FullPath() == "/api/v1/settings/assistant" && c.Request.Method == http.MethodPut {
			resource = "assistant_settings"
		}
		if resource == "hosts" && (id == "" || c.Request.Method == http.MethodDelete || len(parts) > 2 && parts[2] != "status" && parts[2] != "capabilities") {
			return
		}
		if resource == "dns" && len(parts) >= 4 && parts[3] == "certificates" {
			resource = "domain_certificates"
		}
		ctx := pipelineRequestContext(c)
		switch c.FullPath() {
		case "/api/v1/applications/:id/compose-file", "/api/v1/applications/:id/delivery-profile", "/api/v1/applications/:id/compose-services",
			"/api/v1/applications/:id/workflows/:workflow_id/validate", "/api/v1/workflows/compose-services",
			"/api/v1/workflow-templates/validate", "/api/v1/workflows/deployment-script/check", "/api/v1/deployment-plans/script/check":
			// 解析和校验不写入资源。
			return
		case "/api/v1/applications/:id/workflows/:workflow_id/pipeline-runs":
			// 由运行创建事务提交后统一通知，不使应用和流水线目录失效。
			return
		case "/api/v1/workflows/:id/applications":
			// 这里的 id 是模板 ID，关联后应用与流水线的列表结构同时改变。
			bus.Changed(ctx, "applications", "")
			bus.Changed(ctx, "workflows", "")
			return
		}
		if resource == "applications" && len(parts) > 2 {
			switch parts[2] {
			case "domain":
				resource = "application_domains"
			case "sync":
				resource = "application_sync"
			case "status":
				// 状态改变可能使对象移入或移出当前筛选结果。
				bus.Changed(ctx, "applications", "")
			case "workflows", "delivery-workflows", "compose-delivery-workflows":
				bus.Changed(ctx, "workflows", c.Param("workflow_id"))
				id = ""
			default:
				// 嵌套资源变化只刷新当前项目，不向应用分配目标转发。
				id = ""
			}
		}
		if resource == "workflow_templates" && c.Request.Method == http.MethodDelete {
			// 模板已物理删除，使用本次授权通过的项目范围。
			id = ""
		}
		bus.Changed(ctx, resource, id)
	}
}

func currentStreamPermission(ctx context.Context, service *access.Service, user *model.User, permission string) (bool, error) {
	allowed, err := service.HasPermission(ctx, user, permission)
	if err != nil || !allowed || !access.ProjectPermission(permission) {
		return allowed, err
	}
	// 长连接与普通项目请求采用相同的双重检查，不能等待跨实例策略通知到达才撤权。
	return service.HasCurrentProjectPermission(ctx, user, permission)
}

// 长连接继续检查会话、权限与部门；调动部门或注销后不沿用握手时的权限。
func streamAuthorization(deps Dependencies, c *gin.Context, permissions ...string) func() bool {
	requestContext := c.Request.Context()
	check := requestAuthorization(deps, c, permissions...)
	return func() bool { return check(requestContext) == nil }
}

// 请求的身份与范围只捕获一次；调用时复核当前授权，并保留存储故障与撤权的区别。
func requestAuthorization(deps Dependencies, c *gin.Context, permissions ...string) func(context.Context) error {
	initial, ok := currentUser(c)
	if !ok {
		return func(context.Context) error { return errRequestAuthorizationDenied }
	}
	identity := *initial
	initialScope, _ := database.DepartmentScopeFromContext(c.Request.Context())
	resourceProof, resourceScoped := projectResourceAssociation(c)
	token, _ := c.Cookie(deps.AuthConfig.CookieName)
	return func(requestContext context.Context) error {
		ctx, cancel := context.WithTimeout(requestContext, 3*time.Second)
		defer cancel()
		// 数据读取可使用应用原归属，持续鉴权始终固定为最初的访问项目。
		ctx = database.WithDepartmentScope(ctx, initialScope)
		session, err := deps.Sessions.Get(ctx, token)
		if errors.Is(err, auth.ErrSessionNotFound) || (err == nil && session.UserID != identity.ID) {
			err = errRequestAuthorizationDenied
		}
		if err == nil {
			var user *model.User
			// 跨部门项目的资源归属与操作者部门可能不同。只按握手身份重读本人，
			// 后续项目、资源和动作复核仍使用原请求范围。
			identityCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: identity.ID, DepartmentID: identity.DepartmentID})
			user, err = deps.Accounts.FindByID(identityCtx, identity.ID)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				err = errRequestAuthorizationDenied
			}
			if err == nil && (user.ID != identity.ID || !user.IsActive || session.AuthVersion != user.AuthVersion || user.DepartmentID != identity.DepartmentID || user.IsSuperuser != identity.IsSuperuser) {
				err = errRequestAuthorizationDenied
			}
			if err == nil && initialScope.ProjectID != "" {
				project, scopeErr := deps.Access.ResolveProject(ctx, user, initialScope.ProjectID)
				if errors.Is(scopeErr, access.ErrProjectNotFound) {
					err = errRequestAuthorizationDenied
				} else if scopeErr != nil {
					err = scopeErr
				} else if !project.IsActive {
					err = errRequestAuthorizationDenied
				}
			}
			if err == nil {
				if resourceScoped {
					err = currentProjectResourceAssociation(ctx, deps, user, resourceProof)
				}
			}
			if err == nil {
				var allowed bool
				for _, permission := range permissions {
					allowed, err = currentStreamPermission(ctx, deps.Access, user, permission)
					if err != nil || allowed {
						break
					}
				}
				if err == nil && !allowed {
					err = errRequestAuthorizationDenied
				}
			}
		}
		if err != nil {
			deps.Logger.Warn("实时会话授权已失效", "operation", "realtime_authorization", "user_id", identity.ID, "project_id", initialScope.ProjectID, "err", err)
		}
		return err
	}
}

func streamState(deps Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requestedSocketProtocol(c.Request, stateSubprotocol) {
			deps.Logger.Warn("状态连接协议无效", "operation", "realtime_handshake", "request_id", requestIDFrom(c))
			writeError(c, http.StatusBadRequest, "invalid_state_protocol", "状态连接参数无效")
			return
		}
		user, _ := currentUser(c)
		subscription, err := deps.Realtime.SubscribeEvents(c.Request.Context(), user)
		if err != nil {
			deps.Logger.Warn("订阅状态通知失败", "operation", "realtime_subscribe", "request_id", requestIDFrom(c), "err", err)
			writeError(c, http.StatusServiceUnavailable, "realtime_unavailable", "实时状态暂不可用，请稍后重试")
			return
		}
		defer subscription.Close()
		upgrader := websocket.Upgrader{HandshakeTimeout: 10 * time.Second, Subprotocols: []string{stateSubprotocol}}
		connection, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			deps.Logger.Warn("状态连接握手失败", "operation", "realtime_upgrade", "request_id", requestIDFrom(c), "err", err)
			return
		}
		defer connection.Close()
		logger := deps.Logger.With("operation", "realtime_state_stream", "request_id", requestIDFrom(c), "user_id", user.ID)
		subscriptions := make(chan stateSubscription, 1)
		done := readSocketFrames(connection, logger, subscriptions)
		defer closeSocketNormally(connection, done)
		authorized := streamAuthorization(deps, c, stateStreamPermissions...)
		var scope stateScope
		var revision uint64
		write := func(event stateEvent) error {
			err := connection.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err == nil {
				err = connection.WriteJSON(event)
			}
			if err != nil {
				logger.Warn("发送状态事件失败", "event_type", event.Type, "err", err)
			}
			return err
		}
		if err := write(stateEvent{Type: "resync"}); err != nil {
			return
		}
		snapshots := newStateSnapshots(c, deps, write)
		defer snapshots.stopAgents()
		inventory := deps.Kubernetes.NewInventoryWatch()
		defer inventory.Replace(nil)
		var inventoryFlush <-chan time.Time
		messages := subscription.ChannelWithSubscriptions(redis.WithChannelSize(64))
		var flush <-chan time.Time
		heartbeat := time.NewTicker(20 * time.Second)
		defer heartbeat.Stop()
		dirty := make(map[string]map[realtime.Change]struct{})
		for {
			select {
			case <-c.Request.Context().Done():
				return
			case <-done:
				return
			case update := <-subscriptions:
				if update.Revision <= revision {
					continue
				}
				scope, revision = update.index(), update.Revision
				inventory.Replace(scope["kube_inventory"])
				// 只确认版本，不回显对象是否存在或可访问。发送前仍须核验权限。
				if err := write(stateEvent{Type: "subscribed", Revision: revision}); err != nil {
					return
				}
				if err := snapshots.replace(scope); err != nil {
					return
				}
			case <-inventory.Changed():
				if inventoryFlush == nil {
					inventoryFlush = time.After(200 * time.Millisecond)
				}
			case <-inventoryFlush:
				inventoryFlush = nil
				if len(scope["kube_inventory"]) == 0 {
					continue
				}
				if !authorized() {
					closeSocketPolicy(connection)
					return
				}
				if err := flushInventoryEvents(c.Request.Context(), deps, user, inventory, write); err != nil {
					logger.Warn("推送集群资源变更失败", "err", err)
					return
				}
			case <-snapshots.agentChanges:
				if err := snapshots.readAgents(false); err != nil {
					return
				}
			case <-snapshots.offline:
				if err := snapshots.readAgents(false); err != nil {
					return
				}
			case <-snapshots.samples:
				if err := snapshots.readSample(false); err != nil {
					return
				}
			case incoming, open := <-messages:
				if !open {
					return
				}
				if len(scope) == 0 {
					continue
				}
				switch event := incoming.(type) {
				case *redis.Subscription:
					// Redis 重连会为每个频道确认一次订阅，只补一次快照。
					dirty["resync"] = nil
				case *redis.Message:
					change := realtime.ParseChange(event.Payload)
					resource := change.Resource
					if resource != "resync" && !scope.matches(change) {
						continue
					}
					if resource == "resync" {
						dirty["resync"] = nil
					} else if _, ok := statePermissions[resource]; ok {
						items := dirty[resource]
						if items == nil {
							items = make(map[realtime.Change]struct{})
							dirty[resource] = items
						}
						// 汇总只占一个失效标记。页外更新再多，也不能把列表挤成整页刷新。
						if !scope.matchesObject(change) {
							break
						}
						// 无定位信息或批量过大时，退化为本资源一次校准。
						all := realtime.Change{Resource: resource}
						if _, generic := items[all]; !generic {
							if change.ID == "" || (resource != "cluster_topology" && len(items) >= 256) {
								clear(items)
								change = all
							}
							items[change] = struct{}{}
						}
					}
				}
				if len(dirty) > 0 && flush == nil {
					flush = time.After(300 * time.Millisecond)
				}
			case <-flush:
				flush = nil
				// 合并等待期间可能已经翻页、收起详情或取消订阅。
				for resource, changes := range dirty {
					if resource == "resync" && len(scope) > 0 {
						continue
					}
					for change := range changes {
						if !scope.matchesObject(change) {
							delete(changes, change)
						}
					}
					if len(changes) == 0 && !scope["summary"][resource] {
						delete(dirty, resource)
					}
				}
				if len(dirty) == 0 {
					continue
				}
				if !authorized() {
					closeSocketPolicy(connection)
					return
				}
				if _, ok := dirty["resync"]; ok {
					clear(dirty)
					if err := write(stateEvent{Type: "resync"}); err != nil {
						return
					}
					continue
				}
				outgoing := stateEvent{Type: "changed"}
				checked := map[string]bool{}
				for resource, changes := range dirty {
					for _, permission := range statePermissions[resource] {
						allowed, known := checked[permission]
						if !known {
							var permissionErr error
							allowed, permissionErr = currentStreamPermission(c.Request.Context(), deps.Access, user, permission)
							if permissionErr != nil {
								logger.Warn("检查状态通知权限失败", "operation", "realtime_permission", "permission", permission, "err", permissionErr)
								return
							}
							checked[permission] = allowed
						}
						if !allowed {
							continue
						}
						if resource == "host_bandwidth" {
							// 限速通知与抽屉同权，避免仅有目录查看权限时推断主机是否正被调速。
							for _, code := range []string{access.PermissionClusterUpdate, access.PermissionClusterExecute} {
								ok, err := currentStreamPermission(c.Request.Context(), deps.Access, user, code)
								if err != nil {
									logger.Warn("检查动态限速通知权限失败", "operation", "host_bandwidth_stream", "permission", code, "err", err)
									return
								}
								if !ok {
									allowed = false
									break
								}
							}
							if !allowed {
								continue
							}
						}
						if resource == "cluster_topology" {
							if deps.Kubernetes == nil {
								continue
							}
							ids := make([]string, 0, len(changes))
							for change := range changes {
								ids = append(ids, change.ID)
							}
							if len(ids) == 0 {
								continue
							}
							// 拓扑和主机接口按操作者部门读取，不能沿用跨部门项目的所属部门。
							scope := database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, AllDepartments: user.IsSuperuser}
							ctx, cancel := context.WithTimeout(database.WithDepartmentScope(c.Request.Context(), scope), 3*time.Second)
							visible := deps.Kubernetes.ReadableTopologyChanges(ctx, ids)
							cancel()
							for change := range changes {
								if !visible[change.ID] {
									delete(changes, change)
								}
							}
							if len(changes) == 0 {
								continue
							}
						}
						if scope["summary"][resource] {
							outgoing.Summaries = append(outgoing.Summaries, resource)
						}
						if !scope.matchesObjectChanges(resource, changes) {
							break
						}
						outgoing.Resources = append(outgoing.Resources, resource)
						for change := range changes {
							// 概览需要知道总量变化，未点名的对象不向浏览器发送标识。
							if change.ID != "" && scope.explicit(change) {
								outgoing.Changes = append(outgoing.Changes, change)
							}
						}
						break
					}
				}
				clear(dirty)
				if len(outgoing.Resources) > 0 || len(outgoing.Summaries) > 0 {
					if err := write(outgoing); err != nil {
						return
					}
				}
			case <-heartbeat.C:
				if !authorized() {
					closeSocketPolicy(connection)
					return
				}
				if err := write(stateEvent{Type: "heartbeat"}); err != nil {
					return
				}
				if err := connection.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					logger.Warn("发送状态心跳失败", "err", err)
					return
				}
			}
		}
	}
}

func flushInventoryEvents(ctx context.Context, deps Dependencies, user *model.User, inventory *kube.InventoryWatch, write func(stateEvent) error) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	// 平台资源在 Take 中按命中集群批量读取最新账号权限，逐项只检查策略缓存。
	// 发布资源沿用项目授权，未订阅的资源不做额外查询。
	allowed := map[string]bool{}
	for permission, delivery := range inventory.PendingPermissions() {
		var err error
		if delivery {
			allowed[permission], err = currentStreamPermission(ctx, deps.Access, user, permission)
		} else {
			allowed[permission], err = deps.Access.HasCasbinPermission(ctx, user, permission)
		}
		if err != nil {
			return err
		}
	}
	// 集群工作区沿用操作者部门；发布抽屉保留原项目和目标授权。
	platform := database.WithDepartmentScope(database.WithoutProjectResourceVisibility(ctx), database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, AllDepartments: user.IsSuperuser})
	for id, resources := range inventory.Take(platform, ctx, allowed) {
		if err := write(stateEvent{Type: "snapshot", Resource: "kube_inventory", ID: id, Data: resources}); err != nil {
			return err
		}
	}
	return nil
}

func requestedSocketProtocol(request *http.Request, expected string) bool {
	for _, protocol := range websocket.Subprotocols(request) {
		if protocol == expected {
			return true
		}
	}
	return false
}

// 即使不接收业务输入也必须持续读帧，才能处理 Close/Ping/Pong。
func readSocketControl(connection *websocket.Conn, logger *slog.Logger) <-chan struct{} {
	return readSocketFrames(connection, logger, nil)
}

type stateSubscription struct {
	Type     string              `json:"type"`
	Revision uint64              `json:"revision"`
	Scope    map[string][]string `json:"scope"`
}

type stateScope map[string]map[string]bool

func (s stateSubscription) index() stateScope {
	scope := make(stateScope)
	for resource, ids := range s.Scope {
		if _, ok := statePermissions[resource]; !ok && resource != "summary" && resource != "build_agents" && resource != "system_metrics" && resource != "kube_inventory" {
			continue
		}
		selected := make(map[string]bool, len(ids))
		for _, id := range ids {
			if resource == "summary" {
				switch id {
				case "applications", "deployments", "pipeline_runs", "release_plans", "hosts", "clusters", "docker_containers", "health", "assistant_settings":
					selected[id] = true
				}
			} else if id != "" && (resource != "cluster_topology" || id != "*") {
				selected[id] = true
			}
		}
		scope[resource] = selected
	}
	return scope
}

// 统计信号与列表结构变化分开，避免同一连接上的列表被页外统计事件唤醒。
func (scope stateScope) matches(change realtime.Change) bool {
	return scope["summary"][change.Resource] || scope.matchesObject(change)
}

func (scope stateScope) matchesObjectChanges(resource string, changes map[realtime.Change]struct{}) bool {
	if _, exists := scope[resource]; !exists {
		return false
	}
	for change := range changes {
		if scope.matchesObject(change) {
			return true
		}
	}
	return false
}

func (scope stateScope) matchesObject(change realtime.Change) bool {
	ids, subscribed := scope[change.Resource]
	if !subscribed {
		return false
	}
	if change.ID == "" {
		return change.Resource != "cluster_topology"
	}
	return ids["*"] || scope.explicit(change)
}

func (scope stateScope) explicit(change realtime.Change) bool {
	ids := scope[change.Resource]
	return ids[change.ID] ||
		change.ApplicationID != "" && ids["app:"+change.ApplicationID] ||
		change.WorkflowID != "" && ids["workflow:"+change.WorkflowID]
}

func readSocketFrames(connection *websocket.Conn, logger *slog.Logger, subscriptions chan stateSubscription) <-chan struct{} {
	done := make(chan struct{})
	if subscriptions == nil {
		connection.SetReadLimit(4096)
	} else {
		// 只允许有界的订阅帧，普通日志等连接保持原限制。
		connection.SetReadLimit(256 << 10)
	}
	_ = connection.SetReadDeadline(time.Now().Add(60 * time.Second))
	connection.SetPongHandler(func(string) error { return connection.SetReadDeadline(time.Now().Add(60 * time.Second)) })
	go func() {
		defer close(done)
		for {
			kind, frame, err := connection.ReadMessage()
			if err != nil {
				logSocketControlError(logger, err)
				return
			}
			if subscriptions == nil || kind != websocket.TextMessage {
				continue
			}
			var subscription stateSubscription
			if err := json.Unmarshal(frame, &subscription); err != nil || subscription.Type != "subscribe" || subscription.Revision == 0 {
				logger.Warn("状态连接订阅格式无效", "operation", "realtime_subscribe", "err", err)
				closeSocketPolicy(connection)
				return
			}
			// 每帧都是完整范围，快速切换时仅保留最后一帧。这里是唯一写入方。
			select {
			case <-subscriptions:
			default:
			}
			subscriptions <- subscription
		}
	}()
	return done
}

func logSocketControlError(logger *slog.Logger, err error) {
	// CloseError.Text 来自客户端，可夹带任意内容；诊断只保留类型和关闭码。
	code := 0
	var closed *websocket.CloseError
	if errors.As(err, &closed) {
		code = closed.Code
	}
	if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.ClosePolicyViolation) {
		logger.Debug("实时连接已关闭", "close_code", code, "error_type", fmt.Sprintf("%T", err))
	} else {
		logger.Warn("实时连接异常断开", "close_code", code, "error_type", fmt.Sprintf("%T", err))
	}
}

func closeSocketNormally(connection *websocket.Conn, done <-chan struct{}) {
	_ = connection.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	// 等待对端确认关闭，避免代理仍转发关闭帧时底层 TCP 已被销毁。
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func closeSocketPolicy(connection *websocket.Conn) {
	_ = connection.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "登录或权限已变化，请重新登录"), time.Now().Add(time.Second))
}
