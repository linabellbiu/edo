package httpapi

import (
	"context"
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
	Changes   []realtime.Change `json:"changes,omitempty"`
}

// 状态推送与集群目录、连接状态接口共用准入权限，部门范围仍取当前账号。
var clusterListPermissions = append([]string{access.PermissionClusterRead, kubernetesRBACRead, kubernetesRBACManage}, kube.ResourceReadPermissions()...)

// 项目与基础设施独立订阅。每次推送按资源复核读取权限，多个资源共享本批核验。
var statePermissions = map[string][]string{
	"applications": {"application.read"}, "application_sync": {"application.read"},
	"pipeline_runs": {"pipeline_run.read"}, "release_plans": {"release_plan.read"},
	"deployments": {access.PermissionDeploymentRead}, "deployment_runtime": {access.PermissionDeploymentRead},
	"deployment_plans": {"deployment_plan.read"}, "artifacts": {"artifact.read"},
	"hosts": {access.PermissionClusterRead, access.PermissionDeploymentRead}, "host_resources": {access.PermissionClusterRead, access.PermissionDeploymentRead},
	"clusters": clusterListPermissions, "docker_containers": {access.PermissionClusterRead},
	"health": {access.PermissionSystemRead}, "assistant_settings": {access.PermissionAssistantRead},
	"workflows": {"workflow.read"}, "workflow_templates": {"workflow.read"}, "workflow_runtime": {"workflow.read"},
	"application_domains": {"application.read"}, "domain_certificates": {access.PermissionDNSRead},
	"cluster_rbac":      {kubernetesRBACRead, kubernetesRBACManage},
	"k3s_installations": {access.PermissionClusterCreate, "kubernetes.node.create", access.PermissionK3sUninstall},
}

var stateStreamPermissions = append([]string{
	"application.read", "workflow.read", "pipeline_run.read", "release_plan.read", "deployment_plan.read",
	access.PermissionDeploymentRead, "artifact.read", access.PermissionDNSRead, access.PermissionSystemRead,
	access.PermissionAssistantRead, access.PermissionClusterCreate, "kubernetes.node.create", access.PermissionK3sUninstall,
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
		if resource == "applications" && len(parts) > 2 && parts[2] == "domain" {
			resource = "application_domains"
		}
		if resource == "applications" && len(parts) > 2 && parts[2] != "status" {
			// 嵌套资源变化只刷新当前项目，不向应用分配目标转发。
			id = ""
		}
		ctx := pipelineRequestContext(c)
		if resource == "applications" && len(parts) > 2 && parts[2] == "workflows" {
			bus.Changed(ctx, "workflows", "")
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
		done := readSocketControl(connection, logger)
		defer closeSocketNormally(connection, done)
		authorized := streamAuthorization(deps, c, stateStreamPermissions...)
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
			case incoming, open := <-messages:
				if !open {
					return
				}
				switch event := incoming.(type) {
				case *redis.Subscription:
					// Redis 重连会为每个频道确认一次订阅，只补一次快照。
					dirty["resync"] = nil
				case *redis.Message:
					change := realtime.ParseChange(event.Payload)
					resource := change.Resource
					if resource == "resync" {
						dirty["resync"] = nil
					} else if _, ok := statePermissions[resource]; ok {
						items := dirty[resource]
						if items == nil {
							items = make(map[realtime.Change]struct{})
							dirty[resource] = items
						}
						// 无定位信息或批量过大时，退化为本资源一次校准。
						all := realtime.Change{Resource: resource}
						if _, generic := items[all]; !generic {
							if change.ID == "" || len(items) >= 256 {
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
						outgoing.Resources = append(outgoing.Resources, resource)
						for change := range changes {
							if change.ID != "" {
								outgoing.Changes = append(outgoing.Changes, change)
							}
						}
						break
					}
				}
				clear(dirty)
				if len(outgoing.Resources) > 0 {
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
	done := make(chan struct{})
	connection.SetReadLimit(4096)
	_ = connection.SetReadDeadline(time.Now().Add(60 * time.Second))
	connection.SetPongHandler(func(string) error { return connection.SetReadDeadline(time.Now().Add(60 * time.Second)) })
	go func() {
		defer close(done)
		for {
			if _, _, err := connection.ReadMessage(); err != nil {
				logSocketControlError(logger, err)
				return
			}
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
