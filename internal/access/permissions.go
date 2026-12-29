package access

import "strings"

type Permission struct {
	Scope        string `json:"scope"`
	Code         string `json:"code"`
	Group        string `json:"group"`
	Description  string `json:"description"`
	Resource     string `json:"resource"`
	ResourceName string `json:"resource_name"`
	Action       string `json:"action"`
	ActionName   string `json:"action_name"`
	Name         string `json:"name"`
	Dangerous    bool   `json:"dangerous"`
}

const (
	PermissionSystemRead            = "system.read"
	PermissionAssistantRead         = "assistant.read"
	PermissionAssistantExecute      = "assistant.execute"
	PermissionAssistantPlatformRead = "assistant.platform.read"
	PermissionAssistantAPIKeyRead   = "assistant.api_key.read"

	PermissionUserRead          = "user.read"
	PermissionUserCreate        = "user.create"
	PermissionUserUpdate        = "user.update"
	PermissionUserDelete        = "user.delete"
	PermissionUserPasswordReset = "user.password.reset"

	PermissionRoleRead   = "role.read"
	PermissionRoleCreate = "role.create"
	PermissionRoleUpdate = "role.update"
	PermissionRoleDelete = "role.delete"

	PermissionDepartmentRead   = "department.read"
	PermissionDepartmentCreate = "department.create"
	PermissionDepartmentUpdate = "department.update"
	PermissionDepartmentDelete = "department.delete"

	PermissionAuditRead             = "audit.read"
	PermissionProjectResourceMove   = "project.resource.move"
	PermissionProjectResourceRead   = "project.resource.read"
	PermissionProjectResourceAssign = "project.resource.assign"
	PermissionApplicationAssign     = "application.assign"

	PermissionIdentityRead   = "identity.read"
	PermissionIdentityCreate = "identity.create"
	PermissionIdentityUpdate = "identity.update"

	PermissionRepositoryRead    = "repository.read"
	PermissionRepositoryCreate  = "repository.create"
	PermissionRepositoryUpdate  = "repository.update"
	PermissionRepositoryDelete  = "repository.delete"
	PermissionRepositoryExecute = "repository.execute"

	PermissionCredentialRead       = "credential.read"
	PermissionCredentialSecretRead = "credential.secret.read"
	PermissionCredentialCreate     = "credential.create"
	PermissionCredentialUpdate     = "credential.update"
	PermissionCredentialDelete     = "credential.delete"

	PermissionDNSRead    = "dns.read"
	PermissionDNSCreate  = "dns.create"
	PermissionDNSUpdate  = "dns.update"
	PermissionDNSDelete  = "dns.delete"
	PermissionDNSExecute = "dns.execute"

	PermissionDeliveryRead    = "delivery.read"
	PermissionDeliveryCreate  = "delivery.create"
	PermissionDeliveryUpdate  = "delivery.update"
	PermissionDeliveryDelete  = "delivery.delete"
	PermissionDeliveryExecute = "delivery.execute"

	PermissionDeploymentRead    = "deployment.read"
	PermissionDeploymentCreate  = "deployment.create"
	PermissionDeploymentUpdate  = "deployment.update"
	PermissionDeploymentDelete  = "deployment.delete"
	PermissionDeploymentExecute = "deployment.execute"
	PermissionDeploymentReview  = "deployment.review"
	PermissionContainerRestart  = "deployment.container.restart"
	PermissionContainerStop     = "deployment.container.stop"
	PermissionContainerRecreate = "deployment.container.recreate"

	PermissionClusterRead    = "cluster.read"
	PermissionClusterCreate  = "cluster.create"
	PermissionClusterUpdate  = "cluster.update"
	PermissionClusterDelete  = "cluster.delete"
	PermissionClusterExecute = "cluster.execute"
	PermissionK3sUninstall   = "kubernetes.k3s.uninstall"

	PermissionTerminalOpen       = "terminal.open"
	PermissionHostTerminalOpen   = "host.terminal.open"
	PermissionTerminalFileRead   = "terminal.file.read"
	PermissionTerminalFileUpload = "terminal.file.upload"
	PermissionTerminalFileEdit   = "terminal.file.edit"

	PermissionTaskRead    = "task.read"
	PermissionTaskExecute = "task.execute"

	PermissionConfigRead    = "config.read"
	PermissionConfigCreate  = "config.create"
	PermissionConfigUpdate  = "config.update"
	PermissionConfigExecute = "config.execute"

	PermissionNotificationRead    = "notification.read"
	PermissionNotificationCreate  = "notification.create"
	PermissionNotificationUpdate  = "notification.update"
	PermissionNotificationExecute = "notification.execute"

	PermissionMonitorRead    = "monitor.read"
	PermissionMonitorCreate  = "monitor.create"
	PermissionMonitorUpdate  = "monitor.update"
	PermissionMonitorExecute = "monitor.execute"

	PermissionSchedulerRead   = "scheduler.read"
	PermissionSchedulerCreate = "scheduler.create"
	PermissionSchedulerUpdate = "scheduler.update"
)

// 旧权限常量只用于已有数据迁移和滚动升级，不会出现在权限目录中。
const (
	PermissionUserManage         = "user.manage"
	PermissionRoleManage         = "role.manage"
	PermissionIdentityManage     = "identity.manage"
	PermissionRepositoryManage   = "repository.manage"
	PermissionCredentialManage   = "credential.manage"
	PermissionDNSManage          = "dns.manage"
	PermissionDeliveryManage     = "delivery.manage"
	PermissionDeliveryRun        = "delivery.run"
	PermissionDeploymentManage   = "deployment.manage"
	PermissionDeploymentRun      = "deployment.run"
	PermissionClusterManage      = "cluster.manage"
	PermissionTaskManage         = "task.manage"
	PermissionConfigManage       = "config.manage"
	PermissionNotificationManage = "notification.manage"
	PermissionMonitorManage      = "monitor.manage"
	PermissionSchedulerManage    = "scheduler.manage"
)

func permission(code, group, resource, resourceName, action, actionName, description string, dangerous bool) Permission {
	return Permission{
		Code:         code,
		Group:        group,
		Description:  description,
		Resource:     resource,
		ResourceName: resourceName,
		Action:       action,
		ActionName:   actionName,
		Name:         actionName + resourceName,
		Dangerous:    dangerous,
	}
}

var catalog = append([]Permission{
	// 1. 概览
	permission(PermissionSystemRead, "概览", "system", "概览", "read", "查看", "访问「概览」页，查看平台运行状态、基础服务健康度与系统版本", false),

	// 2. 持续交付（与 workspacePermissions 中的持续交付业务合并在同一分组下）
	permission(PermissionRepositoryRead, "持续交付", "repository", "代码仓库", "read", "查看", "查看「代码仓库」配置和同步状态", false),
	permission(PermissionRepositoryCreate, "持续交付", "repository", "代码仓库", "create", "创建", "创建代码仓库连接", false),
	permission(PermissionRepositoryUpdate, "持续交付", "repository", "代码仓库", "update", "修改", "修改或启停代码仓库连接", false),
	permission(PermissionRepositoryDelete, "持续交付", "repository", "代码仓库", "delete", "删除", "删除代码仓库连接", true),
	permission(PermissionRepositoryExecute, "持续交付", "repository", "代码仓库", "execute", "同步与测试", "测试代码仓库连接或触发同步", true),

	permission(PermissionCredentialRead, "持续交付", "credential", "令牌", "read", "查看", "查看个人令牌和当前项目的项目令牌", false),
	permission(PermissionCredentialSecretRead, "持续交付", "credential", "令牌密钥原文", "read_secret", "查看", "查看本人或当前项目的 Git 令牌、SSH 私钥原文并记录审计", true),
	permission(PermissionCredentialCreate, "持续交付", "credential", "令牌", "create", "创建", "创建个人令牌或当前项目的项目令牌", false),
	permission(PermissionCredentialUpdate, "持续交付", "credential", "令牌", "update", "修改", "修改个人令牌或当前项目的项目令牌", false),
	permission(PermissionCredentialDelete, "持续交付", "credential", "令牌", "delete", "删除", "删除个人令牌或当前项目的项目令牌", true),

	permission(PermissionDeploymentRead, "持续交付", "deployment", "部署与发布记录", "read", "查看", "查看主机组、发布记录与部署运行状态", false),
	permission(PermissionDeploymentCreate, "持续交付", "deployment", "部署与发布记录", "create", "创建", "创建主机组和部署配置", false),
	permission(PermissionDeploymentUpdate, "持续交付", "deployment", "部署与发布记录", "update", "修改", "修改或启停主机组和部署配置", false),
	permission(PermissionDeploymentDelete, "持续交付", "deployment", "部署与发布记录", "delete", "删除", "删除主机组和部署配置", true),
	permission(PermissionDeploymentExecute, "持续交付", "deployment", "部署与回滚", "execute", "执行", "执行发布、回滚、扩缩容或移除运行资源", true),
	permission(PermissionDeploymentReview, "持续交付", "deployment", "发布审核节点", "review", "审批", "审批流水线中的发布审核节点", true),
	permission(PermissionContainerRestart, "持续交付", "deployment.container", "部署容器", "restart", "重启", "重启所选部署容器；配置变更需要同时拥有重建权限", true),
	permission(PermissionContainerStop, "持续交付", "deployment.container", "部署容器", "stop", "停止", "仅停止所选部署容器", true),
	permission(PermissionContainerRecreate, "持续交付", "deployment.container", "部署容器", "recreate", "重建", "重建 Docker 容器或所选 Compose 服务的全部副本", true),

	permission(PermissionTaskRead, "持续交付", "task", "后台任务", "read", "查看", "查看后台任务状态和输出", false),
	permission(PermissionTaskExecute, "持续交付", "task", "后台任务", "execute", "管理", "取消或重新投递允许重试的后台任务", true),

	permission(PermissionNotificationRead, "持续交付", "notification", "通知与渠道", "read", "查看", "查看通知记录和通知渠道", false),
	permission(PermissionNotificationCreate, "持续交付", "notification", "通知与渠道", "create", "创建", "创建通知渠道或规则", false),
	permission(PermissionNotificationUpdate, "持续交付", "notification", "通知与渠道", "update", "修改", "修改或启停通知渠道和规则", false),
	permission(PermissionNotificationExecute, "持续交付", "notification", "通知渠道", "execute", "测试", "发送通知渠道测试消息", true),

	permission(PermissionSchedulerRead, "持续交付", "scheduler", "定时任务", "read", "查看", "查看定时任务", false),
	permission(PermissionSchedulerCreate, "持续交付", "scheduler", "定时任务", "create", "创建", "创建定时任务", false),
	permission(PermissionSchedulerUpdate, "持续交付", "scheduler", "定时任务", "update", "修改", "修改或启停定时任务", false),

	permission(PermissionAssistantRead, "持续交付", "assistant", "AI 助手", "read", "查看", "查看当前项目内自己的 AI 助手会话", false),
	permission(PermissionAssistantExecute, "持续交付", "assistant", "AI 助手", "execute", "使用", "使用 AI 助手；工具操作仍需对应资源权限和明确确认", false),

	// 3. 基础设施
	permission(PermissionDNSRead, "基础设施", "dns", "域名解析", "read", "查看", "查看 DNS 厂商账号、域名、解析记录、自动注册策略和证书状态", false),
	permission(PermissionDNSCreate, "基础设施", "dns", "域名解析", "create", "创建", "创建 DNS 厂商账号、域名、解析记录或申请证书", false),
	permission(PermissionDNSUpdate, "基础设施", "dns", "域名解析", "update", "修改", "修改或启停 DNS 配置、管理自动注册策略和证书同步目标", false),
	permission(PermissionDNSDelete, "基础设施", "dns", "域名解析", "delete", "删除", "删除 DNS 厂商账号、域名、解析记录或证书配置", true),
	permission(PermissionDNSExecute, "基础设施", "dns", "域名解析连接", "execute", "执行", "测试 DNS 厂商连接或重试证书签发与同步", true),

	permission(PermissionClusterRead, "基础设施", "cluster", "主机与集群", "read", "查看", "查看「主机与集群」中的主机、主机组、Docker 与 Kubernetes 集群列表", false),
	permission(PermissionClusterCreate, "基础设施", "cluster", "主机与集群", "create", "创建", "创建主机、主机组、Docker 或 Kubernetes 集群接入", false),
	permission(PermissionClusterUpdate, "基础设施", "cluster", "主机与集群", "update", "修改", "修改或启停主机、主机组、Docker 或 Kubernetes 集群接入", false),
	permission(PermissionClusterDelete, "基础设施", "cluster", "远程主机", "delete", "删除", "删除不再使用的远程主机", true),
	permission(PermissionClusterExecute, "基础设施", "cluster", "主机与集群连接", "execute", "测试", "测试主机、Docker 或 Kubernetes 连接，或执行 K3s 安装操作", true),

	permission(PermissionHostTerminalOpen, "基础设施", "host.terminal", "主机终端", "open", "打开", "打开主机的交互终端，不自动提权", true),
	permission(PermissionTerminalOpen, "基础设施", "terminal", "容器与 Pod 终端", "open", "打开", "通过 Exec 打开容器或 Pod 交互终端，并允许按需准备受控终端工具；不由查看或日志权限获得", true),
	permission(PermissionTerminalFileRead, "基础设施", "terminal.file", "终端文件", "read", "查看与下载", "浏览、预览和下载目标主机或容器内的普通文件", true),
	permission(PermissionTerminalFileUpload, "基础设施", "terminal.file", "终端文件", "upload", "上传", "向目标主机或容器内上传新文件；覆盖还须查看和编辑权限", true),
	permission(PermissionTerminalFileEdit, "基础设施", "terminal.file", "终端文件", "edit", "编辑", "编辑或覆盖目标主机或容器内的普通文件，不含删除", true),

	// 4. Kubernetes（其余细粒度 Kubernetes 权限在 workspacePermissions 中并入同一分组）
	permission(PermissionK3sUninstall, "Kubernetes", "kubernetes.k3s", "原生 K3s 集群", "uninstall", "卸载", "通过官方脚本卸载 EDO 托管的原生 K3s，删除该主机本地集群及本地持久卷数据", true),

	// 5. 组织与项目（组织与部门、用户管理、公司资料、项目空间）
	permission(PermissionDepartmentRead, "组织与项目", "department", "组织与部门", "read", "查看", "查看「组织与部门」中的部门结构和部门成员", false),
	permission(PermissionDepartmentCreate, "组织与项目", "department", "组织与部门", "create", "创建", "创建部门", false),
	permission(PermissionDepartmentUpdate, "组织与项目", "department", "组织与部门", "update", "修改", "修改部门名称和说明", false),
	permission(PermissionDepartmentDelete, "组织与项目", "department", "组织与部门", "delete", "删除", "删除没有成员和业务资源的部门", true),

	permission(PermissionUserRead, "组织与项目", "user", "用户管理", "read", "查看", "在「组织与部门」中查看当前权限范围内的用户", false),
	permission(PermissionUserCreate, "组织与项目", "user", "用户管理", "create", "创建", "在「组织与部门」中创建用户", false),
	permission(PermissionUserUpdate, "组织与项目", "user", "用户管理", "update", "修改", "修改用户、启停状态、所属部门、角色和权限", true),
	{Code: PermissionUserPasswordReset, Group: "组织与项目", Resource: "user", ResourceName: "用户管理",
		Action: "password.reset", ActionName: "修改密码", Name: "修改用户密码", Dangerous: true,
		Description: "为其他本地用户设置新密码，并使其现有登录会话失效"},
	permission(PermissionUserDelete, "组织与项目", "user", "用户管理", "delete", "删除", "删除用户", true),

	// 6. 系统与安全
	permission(PermissionConfigRead, "系统与安全", "config", "系统设置", "read", "查看", "查看「系统设置」中的安全与接入、界面设置、AI 助手、环境变量、日志与存储配置", false),
	permission(PermissionConfigCreate, "系统与安全", "config", "系统设置", "create", "创建", "在「系统设置」中创建配置及密钥引用", false),
	permission(PermissionConfigUpdate, "系统与安全", "config", "系统设置", "update", "修改", "修改「系统设置」中的安全与接入、界面设置、AI 助手、日志与存储配置", true),
	permission(PermissionConfigExecute, "系统与安全", "config", "系统设置维护", "execute", "执行", "在「系统设置」中执行日志、工作区、缓存或本地制品清理", true),

	permission(PermissionIdentityRead, "系统与安全", "identity", "登录方式", "read", "查看", "查看「系统设置 → 登录方式」中的外部认证配置", false),
	permission(PermissionIdentityCreate, "系统与安全", "identity", "登录方式", "create", "创建", "创建登录方式及上游认证信任；默认角色不能超过当前有效权限", true),
	permission(PermissionIdentityUpdate, "系统与安全", "identity", "登录方式", "update", "修改", "修改或启停登录方式及上游认证信任，可影响已有绑定账户的登录", true),

	permission(PermissionMonitorRead, "系统与安全", "monitor", "系统监控", "read", "查看", "查看「系统监控」中的系统性能、运行日志、监控规则和事件", false),
	permission(PermissionMonitorCreate, "系统与安全", "monitor", "系统监控规则", "create", "创建", "创建系统监控规则", false),
	permission(PermissionMonitorUpdate, "系统与安全", "monitor", "系统监控规则", "update", "修改", "修改或启停系统监控规则", false),
	permission(PermissionMonitorExecute, "系统与安全", "monitor", "系统监控维护", "execute", "执行", "清理消息队列死信或执行系统监控检查", true),

	permission(PermissionRoleRead, "系统与安全", "role", "角色与权限", "read", "查看", "查看「角色与权限」中的角色及其权限配置", false),
	permission(PermissionRoleCreate, "系统与安全", "role", "角色与权限", "create", "创建", "创建角色", false),
	permission(PermissionRoleUpdate, "系统与安全", "role", "角色与权限", "update", "修改", "修改角色名称和权限", true),
	permission(PermissionRoleDelete, "系统与安全", "role", "角色与权限", "delete", "删除", "删除未被使用的角色", true),

	permission(PermissionAuditRead, "系统与安全", "audit", "审计日志", "read", "查看", "查看「审计日志」中的操作记录", false),

	permission(PermissionAssistantPlatformRead, "系统与安全", "assistant.platform", "AI 助手平台排障", "read", "查看", "允许 AI 助手读取 EDO 平台运行指标及脱敏系统日志，包含跨项目运行信息", false),
	permission(PermissionAssistantAPIKeyRead, "系统与安全", "assistant.api_key", "AI 助手密钥原文", "read", "查看", "查看已保存的模型 API Key 并记录审计，需同时具备查看和修改系统设置权限", true),
}, workspacePermissions()...)

// LegacyPermissionExpansions 供迁移代码把旧的聚合权限展开为细粒度权限。
// 返回值保留旧权限实际覆盖的能力，避免升级后无意扩大权限范围。
var LegacyPermissionExpansions = map[string][]string{
	PermissionUserManage:         {PermissionUserCreate, PermissionUserUpdate, PermissionUserDelete},
	PermissionRoleManage:         {PermissionRoleCreate, PermissionRoleUpdate, PermissionRoleDelete},
	PermissionIdentityManage:     {PermissionIdentityCreate, PermissionIdentityUpdate},
	PermissionRepositoryManage:   {PermissionRepositoryCreate, PermissionRepositoryUpdate, PermissionRepositoryDelete, PermissionRepositoryExecute},
	PermissionCredentialManage:   {PermissionCredentialCreate, PermissionCredentialUpdate, PermissionCredentialDelete},
	PermissionDNSManage:          {PermissionDNSCreate, PermissionDNSUpdate, PermissionDNSDelete, PermissionDNSExecute},
	PermissionDeliveryManage:     {PermissionDeliveryCreate, PermissionDeliveryUpdate, PermissionDeliveryDelete},
	PermissionDeliveryRun:        {PermissionDeliveryExecute},
	PermissionDeploymentManage:   {PermissionDeploymentCreate, PermissionDeploymentUpdate, PermissionDeploymentDelete},
	PermissionDeploymentRun:      {PermissionDeploymentExecute},
	PermissionClusterManage:      {PermissionClusterCreate, PermissionClusterUpdate, PermissionClusterDelete, PermissionClusterExecute},
	PermissionTaskManage:         {PermissionTaskExecute},
	PermissionConfigManage:       {PermissionConfigCreate, PermissionConfigUpdate, PermissionConfigExecute},
	PermissionNotificationManage: {PermissionNotificationCreate, PermissionNotificationUpdate, PermissionNotificationExecute},
	PermissionMonitorManage:      {PermissionMonitorCreate, PermissionMonitorUpdate, PermissionMonitorExecute},
	PermissionSchedulerManage:    {PermissionSchedulerCreate, PermissionSchedulerUpdate},
}

var knownPermissions = func() map[string]struct{} {
	result := make(map[string]struct{}, len(catalog)+len(LegacyPermissionExpansions))
	for _, permission := range catalog {
		if !strings.HasPrefix(permission.Code, "delivery.") {
			result[permission.Code] = struct{}{}
		}
	}

	return result
}()

func Catalog() []Permission {
	result := make([]Permission, 0, len(catalog))
	for _, item := range catalog {
		if !strings.HasPrefix(item.Code, "delivery.") {
			result = append(result, item)
		}
	}
	for i := range result {
		result[i].Scope = "platform"
		if ProjectPermission(result[i].Code) {
			result[i].Scope = "project"
		}
	}
	return result
}

func IsKnown(permission string) bool {
	_, ok := knownPermissions[permission]
	return ok
}

func ExpandLegacyPermission(permission string) []string {
	expanded, ok := LegacyPermissionExpansions[permission]
	if !ok {
		return []string{permission}
	}
	return append([]string(nil), expanded...)
}
