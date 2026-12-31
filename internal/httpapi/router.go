package httpapi

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"edo/internal/access"
	"edo/internal/account"
	"edo/internal/applicationassignment"
	"edo/internal/applifetime"
	artifactmanager "edo/internal/artifact"
	"edo/internal/assistant"
	"edo/internal/audit"
	"edo/internal/auth"
	"edo/internal/buildagent"
	"edo/internal/config"
	"edo/internal/configuration"
	"edo/internal/credential"
	"edo/internal/department"
	"edo/internal/deployment"
	dnsmanager "edo/internal/dns"
	"edo/internal/dockerengine"
	environmentmanager "edo/internal/environment"
	hostmanager "edo/internal/host"
	"edo/internal/identity"
	"edo/internal/infrastructure"
	"edo/internal/k3s"
	"edo/internal/kube"
	"edo/internal/logging"
	"edo/internal/logretention"
	"edo/internal/monitor"
	"edo/internal/notification"
	"edo/internal/pipeline"
	"edo/internal/projectresource"
	"edo/internal/projecttransfer"
	"edo/internal/realtime"
	"edo/internal/repository"
	"edo/internal/scheduler"
	"edo/internal/sqlchange"
	"edo/internal/systemmetrics"
	"edo/internal/task"
	"edo/internal/terminal"
)

type Dependencies struct {
	BuildAgents            *buildagent.Hub
	Environment            string
	Database               *sql.DB
	Redis                  Pinger
	NATS                   Pinger
	Logger                 *slog.Logger
	RuntimeLogs            *logging.RuntimeController
	Version                string
	TrustedProxies         []string
	AuthConfig             config.Auth
	Accounts               *account.Service
	Login                  *account.LoginService
	LoginLimiter           *auth.LoginRateLimiter
	Sessions               *auth.SessionStore
	Access                 *access.Service
	Audits                 *audit.Service
	Identities             *identity.Service
	Repositories           *repository.Service
	ProjectTransfers       *projecttransfer.Service
	ProjectResources       *projectresource.Service
	ProjectInfrastructure  *infrastructure.Service
	ApplicationAssignments *applicationassignment.Service
	Pipelines              *pipeline.Service
	SQLChanges             *sqlchange.Service
	Realtime               *realtime.Bus
	Artifacts              *artifactmanager.Service
	Docker                 *dockerengine.Service
	Kubernetes             *kube.Service
	K3s                    *k3s.Service
	Hosts                  *hostmanager.Service
	Environments           *environmentmanager.Service
	Deployments            *deployment.Service
	Departments            *department.Service
	Terminal               *terminal.Service
	Configurations         *configuration.Service
	Credentials            *credential.Service
	DNS                    *dnsmanager.Service
	Lifetimes              *applifetime.Service
	Notifications          *notification.Service
	Monitors               *monitor.Service
	Scheduler              *scheduler.Service
	Tasks                  *task.Service
	SystemMetrics          *systemmetrics.Service
	LogRetention           *logretention.Service
	Assistant              *assistant.Service
}

type errorResponse struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

func NewRouter(deps Dependencies) *gin.Engine {
	if deps.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
	if err := config.ValidateTrustedProxies(deps.TrustedProxies); err != nil {
		deps.Logger.Error("HTTP 可信代理设置无效，已禁用转发地址", "operation", "http_trusted_proxies", "err", err)
	} else if err := router.SetTrustedProxies(deps.TrustedProxies); err != nil {
		deps.Logger.Error("设置 HTTP 可信代理失败，已禁用转发地址", "operation", "http_trusted_proxies", "err", err)
		_ = router.SetTrustedProxies(nil)
	}
	router.Use(requestID(), securityHeaders(), recovery(deps.Logger), accessLog(deps.Logger, deps.RuntimeLogs), requireWebSocketOrigin(deps.Logger))

	health := healthHandler{changes: &healthChanges{bus: deps.Realtime}, database: deps.Database, redis: deps.Redis, nats: deps.NATS, builder: deps.Docker, logger: deps.Logger}
	if deps.BuildAgents.Required() {
		health.builder = nil
	}
	api := router.Group("/api/v1")
	api.GET("/health/live", health.live)
	api.GET("/health/ready", health.ready)
	authAPI := api.Group("/auth")
	authHandler := authHandler{login: deps.Login, accounts: deps.Accounts, sessions: deps.Sessions, access: deps.Access, config: deps.AuthConfig, logger: deps.Logger}
	if deps.Identities != nil && deps.Access != nil {
		deps.Identities.ConfigureProvisioningSync(deps.Access.SyncProvisionedUser)
	}
	identityAPI := identityHandler{service: deps.Identities, auth: authHandler, audits: deps.Audits, logger: deps.Logger}
	authAPI.POST("/login", auditAction(deps.Audits, deps.Logger, "auth.login", "session"), authHandler.handleLogin)
	authAPI.POST("/logout", auditAction(deps.Audits, deps.Logger, "auth.logout", "session"), authHandler.handleLogout)
	authAPI.GET("/providers", identityAPI.listPublic)
	authAPI.POST("/ldap/:id/login", auditAction(deps.Audits, deps.Logger, "auth.ldap.login", "session"), identityAPI.loginLDAP)
	authAPI.POST("/email/:id/code", auditAction(deps.Audits, deps.Logger, "auth.email.code", "session"), identityAPI.sendEmailCode)
	authAPI.POST("/email/:id/login", auditAction(deps.Audits, deps.Logger, "auth.email.login", "session"), identityAPI.loginEmail)
	authAPI.GET("/oauth/:id/start", identityAPI.startOAuth)
	authAPI.GET("/oauth/:id/callback", identityAPI.callbackOAuth)
	// 身份重验不依赖业务读取或旧项目准入，项目移除后仍须通知当前会话。
	authAPI.GET("/events/ws", requireAuth(deps.Accounts, deps.Sessions, deps.Logger, deps.AuthConfig.CookieName), streamAuthEvents(deps))
	repositoryAPI := repositoryHandler{service: deps.Repositories, logger: deps.Logger}

	protected := api.Group("")
	protected.Use(requireAuth(deps.Accounts, deps.Sessions, deps.Logger, deps.AuthConfig.CookieName))
	protected.Use(auditRejectedProjectScope(deps.Audits, deps.Logger))
	protected.Use(projectScope(deps.Access, deps.Logger))
	registerBuildAgentRoutes(api, protected, deps)
	registerSQLChangeRoutes(protected, deps)
	projectAPI := projectHandler{service: deps.Access, logger: deps.Logger}
	protected.GET("/projects", projectAPI.list)
	protected.POST("/projects", auditAction(deps.Audits, deps.Logger, "project.create", "project"), requirePermission(deps.Access, deps.Logger, "project.create"), projectAPI.create)
	protected.GET("/projects/:id", projectAPI.detail)
	protected.PUT("/projects/:id", auditAction(deps.Audits, deps.Logger, "project.update", "project"), projectAPI.update)
	protected.DELETE("/projects/:id", auditAction(deps.Audits, deps.Logger, "project.delete", "project"), projectAPI.remove)
	protected.PUT("/projects/:id/departments/:department_id", auditAction(deps.Audits, deps.Logger, "project.member.update", "project"), requirePermission(deps.Access, deps.Logger, "project.member.update"), projectAPI.changeDepartment)
	protected.DELETE("/projects/:id/departments/:department_id", auditAction(deps.Audits, deps.Logger, "project.member.update", "project"), requirePermission(deps.Access, deps.Logger, "project.member.update"), projectAPI.changeDepartment)
	protected.GET("/departments/:id/projects", requirePermission(deps.Access, deps.Logger, "project.member.update"), projectAPI.departmentProjects)
	protected.PUT("/departments/:id/projects", auditAction(deps.Audits, deps.Logger, "project.member.update", "department"), requirePermission(deps.Access, deps.Logger, "project.member.update"), projectAPI.saveDepartmentProjects)
	protected.PUT("/projects/:id/members/:user_id", auditAction(deps.Audits, deps.Logger, "project.member.update", "project"), projectAPI.addMember)
	protected.DELETE("/projects/:id/members/:user_id", auditAction(deps.Audits, deps.Logger, "project.member.update", "project"), projectAPI.removeMember)
	protected.GET("/organization", requireAnyPermission(deps.Access, deps.Logger, "organization.read", "organization.update"), projectAPI.organization)
	protected.PUT("/organization", auditAction(deps.Audits, deps.Logger, "organization.update", "organization"), requirePermission(deps.Access, deps.Logger, "organization.update"), projectAPI.saveOrganization)
	protected.Use(realtimeMutation(deps.Realtime))
	protected.Use(projectResourceAccess(deps))
	registerProjectResourceRoutes(protected, deps)
	if deps.ProjectInfrastructure != nil {
		RegisterInfrastructureAuthorizationRoutes(protected, deps.ProjectInfrastructure, deps)
	}
	registerProjectTransferRoutes(protected, deps)
	registerApplicationAssignmentRoutes(protected, deps)
	registerK3sRoutes(protected, deps)
	registerKubernetesRBACRoutes(protected, deps)
	registerAssistantRoutes(protected, deps)
	protected.GET("/events/ws", requireAnyPermission(deps.Access, deps.Logger, stateStreamPermissions...), streamState(deps))
	protected.GET("/auth/me", authHandler.handleMe)
	protected.PUT("/auth/password", auditAction(deps.Audits, deps.Logger, "auth.password.change", "user"), authHandler.handleChangePassword)
	protected.GET("/system/info", requirePermission(deps.Access, deps.Logger, access.PermissionSystemRead), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"name": "EDO", "version": deps.Version})
	})
	registerDeliveryOverview(protected, deps)
	systemMetricsAPI := systemMetricsHandler{service: deps.SystemMetrics, logger: deps.Logger}
	protected.GET("/system/metrics", requirePermission(deps.Access, deps.Logger, access.PermissionMonitorRead), systemMetricsAPI.snapshot)
	protected.GET("/system/metrics/ws", requirePermission(deps.Access, deps.Logger, access.PermissionMonitorRead), streamMetrics(deps))
	protected.GET("/system/metrics/history", requirePermission(deps.Access, deps.Logger, access.PermissionMonitorRead), systemMetricsAPI.history)
	protected.DELETE("/system/metrics/queue/dead-messages", auditAction(deps.Audits, deps.Logger, "monitor.dead_letter.clear", "message_queue"), requirePermission(deps.Access, deps.Logger, access.PermissionMonitorExecute), systemMetricsAPI.purgeDeadLetters)
	systemLogsAPI := systemLogHandler{service: deps.RuntimeLogs, logger: deps.Logger}
	protected.GET("/logs", requirePermission(deps.Access, deps.Logger, access.PermissionMonitorRead), systemLogsAPI.list)

	accessAPI := accessHandler{accounts: deps.Accounts, access: deps.Access, audits: deps.Audits, departments: deps.Departments, logger: deps.Logger}
	protected.GET("/permissions", requireAnyPermission(deps.Access, deps.Logger,
		access.PermissionRoleRead, access.PermissionRoleCreate, access.PermissionRoleUpdate,
		access.PermissionRoleDelete, access.PermissionUserUpdate,
	), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"permissions": access.Catalog()})
	})
	protected.GET("/roles", requireAnyPermission(deps.Access, deps.Logger,
		access.PermissionRoleRead, access.PermissionRoleCreate, access.PermissionRoleUpdate, access.PermissionRoleDelete,
		access.PermissionUserCreate, access.PermissionUserUpdate,
	), accessAPI.listRoles)
	protected.POST("/roles", auditAction(deps.Audits, deps.Logger, "role.create", "role"), requirePermission(deps.Access, deps.Logger, access.PermissionRoleCreate), accessAPI.createRole)
	protected.PUT("/roles/:id", auditAction(deps.Audits, deps.Logger, "role.update", "role"), requirePermission(deps.Access, deps.Logger, access.PermissionRoleUpdate), accessAPI.updateRole)
	protected.PATCH("/roles/:id/basic", auditAction(deps.Audits, deps.Logger, "role.basic.update", "role"), requirePermission(deps.Access, deps.Logger, access.PermissionRoleUpdate), accessAPI.updateRoleBasic)
	protected.PUT("/roles/:id/permissions", auditAction(deps.Audits, deps.Logger, "role.permissions.update", "role"), requirePermission(deps.Access, deps.Logger, access.PermissionRoleUpdate), accessAPI.updateRolePermissions)
	protected.DELETE("/roles/:id", auditAction(deps.Audits, deps.Logger, "role.delete", "role"), requirePermission(deps.Access, deps.Logger, access.PermissionRoleDelete), accessAPI.deleteRole)

	protected.GET("/users", requireAnyPermission(deps.Access, deps.Logger,
		access.PermissionUserRead, access.PermissionUserCreate, access.PermissionUserUpdate, access.PermissionUserDelete,
	), accessAPI.listUsers)
	protected.POST("/users", auditAction(deps.Audits, deps.Logger, "user.create", "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserCreate), accessAPI.createUser)
	protected.PATCH("/users/:id/status", auditAction(deps.Audits, deps.Logger, "user.status.update", "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserUpdate), accessAPI.setUserStatus)
	protected.PUT("/users/:id/password", auditAction(deps.Audits, deps.Logger, access.PermissionUserPasswordReset, "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserPasswordReset), accessAPI.resetUserPassword)
	protected.PUT("/users/:id/department", auditAction(deps.Audits, deps.Logger, "user.department.update", "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserUpdate), accessAPI.setUserDepartment)
	protected.PUT("/users/:id/roles", auditAction(deps.Audits, deps.Logger, "user.roles.update", "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserUpdate), accessAPI.setUserRoles)
	protected.PUT("/users/:id/permissions", auditAction(deps.Audits, deps.Logger, "user.permissions.update", "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserUpdate), accessAPI.setUserPermissions)
	protected.PUT("/users/:id/access", auditAction(deps.Audits, deps.Logger, "user.access.update", "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserUpdate), accessAPI.setUserAccess)
	protected.DELETE("/users/:id", auditAction(deps.Audits, deps.Logger, "user.delete", "user"), requirePermission(deps.Access, deps.Logger, access.PermissionUserDelete), accessAPI.deleteUser)

	departmentAPI := departmentHandler{service: deps.Departments, logger: deps.Logger}
	protected.GET("/departments", requireAnyPermission(deps.Access, deps.Logger,
		access.PermissionDepartmentRead, access.PermissionDepartmentCreate, access.PermissionDepartmentUpdate,
		access.PermissionDepartmentDelete, access.PermissionUserCreate, access.PermissionUserUpdate,
	), departmentAPI.list)
	protected.POST("/departments", auditAction(deps.Audits, deps.Logger, "department.create", "department"), requirePermission(deps.Access, deps.Logger, access.PermissionDepartmentCreate), departmentAPI.create)
	protected.PUT("/departments/:id", auditAction(deps.Audits, deps.Logger, "department.update", "department"), requirePermission(deps.Access, deps.Logger, access.PermissionDepartmentUpdate), departmentAPI.update)
	protected.GET("/departments/:id/access", requireSuperuser(deps.Logger), accessAPI.departmentAccess)
	protected.PUT("/departments/:id/access", auditAction(deps.Audits, deps.Logger, "department.access.update", "department"), requireSuperuser(deps.Logger), accessAPI.setDepartmentAccess)
	protected.DELETE("/departments/:id", auditAction(deps.Audits, deps.Logger, "department.delete", "department"), requirePermission(deps.Access, deps.Logger, access.PermissionDepartmentDelete), departmentAPI.delete)
	protected.GET("/audit-logs", requirePermission(deps.Access, deps.Logger, access.PermissionAuditRead), accessAPI.listAuditLogs)
	credentialAPI := credentialHandler{service: deps.Credentials, logger: deps.Logger}
	protected.GET("/git-credentials", requirePermission(deps.Access, deps.Logger, access.PermissionCredentialRead), credentialAPI.list)
	protected.POST("/git-credentials", auditAction(deps.Audits, deps.Logger, "credential.create", "git_credential"), requirePermission(deps.Access, deps.Logger, access.PermissionCredentialCreate), credentialAPI.create)
	protected.PUT("/git-credentials/:id", auditAction(deps.Audits, deps.Logger, "credential.update", "git_credential"), requirePermission(deps.Access, deps.Logger, access.PermissionCredentialUpdate), credentialAPI.update)
	protected.DELETE("/git-credentials/:id", auditAction(deps.Audits, deps.Logger, "credential.delete", "git_credential"), requirePermission(deps.Access, deps.Logger, access.PermissionCredentialDelete), credentialAPI.remove)
	protected.GET("/git-credentials/:id/secret", auditAction(deps.Audits, deps.Logger, "credential.reveal", "git_credential"), requirePermission(deps.Access, deps.Logger, access.PermissionCredentialSecretRead), credentialAPI.reveal)
	dnsAPI := dnsHandler{service: deps.DNS, logger: deps.Logger}
	domainAPI := applicationDomainHandler{dns: deps.DNS, lifetimes: deps.Lifetimes, logger: deps.Logger}
	protected.GET("/dns/domains/:id/registration", requirePermission(deps.Access, deps.Logger, access.PermissionDNSRead), domainAPI.policy)
	protected.PUT("/dns/domains/:id/registration", auditAction(deps.Audits, deps.Logger, "dns.registration.update", "dns_domain"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSUpdate), domainAPI.policy)
	const certificatePath = "/dns/domains/:id/certificates"
	protected.GET(certificatePath, requirePermission(deps.Access, deps.Logger, access.PermissionDNSRead), domainAPI.certificates)
	protected.POST(certificatePath, auditAction(deps.Audits, deps.Logger, "dns.certificate.create", "domain_certificate"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSCreate), domainAPI.saveCertificate)
	protected.PUT(certificatePath, auditAction(deps.Audits, deps.Logger, "dns.certificate.update", "domain_certificate"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSUpdate), domainAPI.saveCertificate)
	protected.POST(certificatePath+"/:certificate_id/retry", auditAction(deps.Audits, deps.Logger, "dns.certificate.retry", "domain_certificate"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSExecute), domainAPI.changeCertificate)
	protected.DELETE(certificatePath+"/:certificate_id", auditAction(deps.Audits, deps.Logger, "dns.certificate.delete", "domain_certificate"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSDelete), domainAPI.changeCertificate)
	protected.GET("/dns/providers", requirePermission(deps.Access, deps.Logger, access.PermissionDNSRead), dnsAPI.listProviders)
	protected.GET("/dns/accounts", requirePermission(deps.Access, deps.Logger, access.PermissionDNSRead), dnsAPI.listAccounts)
	protected.POST("/dns/accounts", auditAction(deps.Audits, deps.Logger, "dns.account.create", "dns_provider_account"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSCreate), dnsAPI.createAccount)
	protected.PUT("/dns/accounts/:id", auditAction(deps.Audits, deps.Logger, "dns.account.update", "dns_provider_account"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSUpdate), dnsAPI.updateAccount)
	protected.PATCH("/dns/accounts/:id/status", auditAction(deps.Audits, deps.Logger, "dns.account.status.update", "dns_provider_account"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSUpdate), dnsAPI.setAccountStatus)
	protected.DELETE("/dns/accounts/:id", auditAction(deps.Audits, deps.Logger, "dns.account.delete", "dns_provider_account"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSDelete), dnsAPI.deleteAccount)
	protected.GET("/dns/domains", requirePermission(deps.Access, deps.Logger, access.PermissionDNSRead), dnsAPI.listDomains)
	protected.POST("/dns/domains", auditAction(deps.Audits, deps.Logger, "dns.domain.create", "dns_domain"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSCreate), dnsAPI.createDomain)
	protected.PUT("/dns/domains/:id", auditAction(deps.Audits, deps.Logger, "dns.domain.update", "dns_domain"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSUpdate), dnsAPI.updateDomain)
	protected.PATCH("/dns/domains/:id/status", auditAction(deps.Audits, deps.Logger, "dns.domain.status.update", "dns_domain"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSUpdate), dnsAPI.setDomainStatus)
	protected.DELETE("/dns/domains/:id", auditAction(deps.Audits, deps.Logger, "dns.domain.delete", "dns_domain"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSDelete), dnsAPI.deleteDomain)
	protected.POST("/dns/domains/:id/test", auditAction(deps.Audits, deps.Logger, "dns.domain.test", "dns_domain"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSExecute), dnsAPI.testDomain)
	protected.GET("/dns/domains/:id/records", requirePermission(deps.Access, deps.Logger, access.PermissionDNSRead), dnsAPI.listRecords)
	protected.POST("/dns/domains/:id/records", auditAction(deps.Audits, deps.Logger, "dns.record.create", "dns_record"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSCreate), dnsAPI.createRecord)
	protected.PUT("/dns/domains/:id/records/:record_id", auditAction(deps.Audits, deps.Logger, "dns.record.update", "dns_record"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSUpdate), dnsAPI.updateRecord)
	protected.DELETE("/dns/domains/:id/records/:record_id", auditAction(deps.Audits, deps.Logger, "dns.record.delete", "dns_record"), requirePermission(deps.Access, deps.Logger, access.PermissionDNSDelete), dnsAPI.deleteRecord)
	protected.GET("/identity-providers", requirePermission(deps.Access, deps.Logger, access.PermissionIdentityRead), identityAPI.list)
	protected.GET("/identity-providers/role-choices", requireAnyPermission(deps.Access, deps.Logger, access.PermissionIdentityCreate, access.PermissionIdentityUpdate), identityAPI.roleChoices)
	protected.POST("/identity-providers", auditAction(deps.Audits, deps.Logger, "identity_provider.create", "identity_provider"), requirePermission(deps.Access, deps.Logger, access.PermissionIdentityCreate), identityAPI.create)
	protected.PUT("/identity-providers/:id", auditAction(deps.Audits, deps.Logger, "identity_provider.update", "identity_provider"), requirePermission(deps.Access, deps.Logger, access.PermissionIdentityUpdate), identityAPI.update)
	protected.PATCH("/identity-providers/:id/status", auditAction(deps.Audits, deps.Logger, "identity_provider.status.update", "identity_provider"), requirePermission(deps.Access, deps.Logger, access.PermissionIdentityUpdate), identityAPI.setStatus)

	protected.GET("/repositories", requirePermission(deps.Access, deps.Logger, access.PermissionRepositoryRead), repositoryAPI.list)
	protected.POST("/repositories", auditAction(deps.Audits, deps.Logger, "repository.create", "repository"), requirePermission(deps.Access, deps.Logger, access.PermissionRepositoryCreate), repositoryAPI.create)
	protected.POST("/repositories/test", auditAction(deps.Audits, deps.Logger, "repository.test", "repository"), requirePermission(deps.Access, deps.Logger, access.PermissionRepositoryExecute), repositoryAPI.testInput)
	protected.PUT("/repositories/:id", auditAction(deps.Audits, deps.Logger, "repository.update", "repository"), requirePermission(deps.Access, deps.Logger, access.PermissionRepositoryUpdate), repositoryAPI.update)
	protected.DELETE("/repositories/:id", auditAction(deps.Audits, deps.Logger, "repository.delete", "repository"), requirePermission(deps.Access, deps.Logger, access.PermissionRepositoryDelete), repositoryAPI.delete)
	protected.PATCH("/repositories/:id/status", auditAction(deps.Audits, deps.Logger, "repository.status.update", "repository"), requirePermission(deps.Access, deps.Logger, access.PermissionRepositoryUpdate), repositoryAPI.setStatus)
	protected.POST("/repositories/:id/test", auditAction(deps.Audits, deps.Logger, "repository.test", "repository"), requirePermission(deps.Access, deps.Logger, access.PermissionRepositoryExecute), repositoryAPI.testConnection)

	pipelineAPI := pipelineHandler{dns: deps.DNS, service: deps.Pipelines, logger: deps.Logger, realtime: deps.Realtime, streamAuth: func(c *gin.Context) func() bool { return streamAuthorization(deps, c, "pipeline_run.read") }}
	artifactAPI := artifactHandler{service: deps.Artifacts, logger: deps.Logger, uploadAuthorization: func(c *gin.Context) func(context.Context) error {
		return applicationRequestAuthorization(deps, c, "artifact.create")
	}, downloadAuthorization: func(c *gin.Context) func(context.Context) error {
		return applicationRequestAuthorization(deps, c, "artifact.read")
	}}
	protected.GET("/applications", requirePermission(deps.Access, deps.Logger, "application.read"), pipelineAPI.listApplications)
	protected.GET("/applications/:id/operation-resources", requirePermission(deps.Access, deps.Logger, "application.read"), applicationProjectAccess(deps), pipelineAPI.applicationOperationResources)
	protected.GET("/applications/:id/image-registries/:registryID/deployment-options", requirePermission(deps.Access, deps.Logger, "image_registry.read"), requirePermission(deps.Access, deps.Logger, "image_registry.execute"), applicationProjectAccess(deps), pipelineAPI.deploymentRegistryOptions)
	protected.GET("/delivery-defaults", requirePermission(deps.Access, deps.Logger, "workflow.read"), requirePermission(deps.Access, deps.Logger, "deployment_plan.read"), pipelineAPI.deliveryDefaults)
	protected.PUT("/delivery-defaults/:kind", auditAction(deps.Audits, deps.Logger, "delivery.defaults.update", "delivery_default"), requirePermission(deps.Access, deps.Logger, "workflow.update"), requirePermission(deps.Access, deps.Logger, "deployment_plan.update"), pipelineAPI.saveDeliveryDefault)
	protected.POST("/applications/:id/delivery-workflows", auditAction(deps.Audits, deps.Logger, "delivery.workflow.create", "release_workflow"), requirePermission(deps.Access, deps.Logger, "application.update"), requirePermission(deps.Access, deps.Logger, "workflow.create"), requirePermission(deps.Access, deps.Logger, "deployment_plan.create"), requirePermission(deps.Access, deps.Logger, "deployment_plan.read"), requirePermission(deps.Access, deps.Logger, "build_plan.read"), requirePermission(deps.Access, deps.Logger, "cluster.read"), requirePermission(deps.Access, deps.Logger, "workflow.read"), requirePermission(deps.Access, deps.Logger, "deployment.read"), applicationProjectAccess(deps), pipelineAPI.createDeliveryWorkflow)
	protected.POST("/applications/:id/compose-delivery-workflows", auditAction(deps.Audits, deps.Logger, "delivery.compose.workflow.create", "release_workflow"), requirePermission(deps.Access, deps.Logger, "application.update"), requirePermission(deps.Access, deps.Logger, "workflow.create"), requirePermission(deps.Access, deps.Logger, "deployment_plan.create"), requirePermission(deps.Access, deps.Logger, "deployment_plan.read"), requirePermission(deps.Access, deps.Logger, "build_plan.read"), requirePermission(deps.Access, deps.Logger, "cluster.read"), requirePermission(deps.Access, deps.Logger, "workflow.read"), requirePermission(deps.Access, deps.Logger, "deployment.read"), applicationProjectAccess(deps), pipelineAPI.createComposeDeliveryWorkflow)
	protected.GET("/applications/:id/domain", requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, "application.update"), applicationProjectAccess(deps), domainAPI.ownerOnly, domainAPI.workspace)
	protected.GET("/applications/:id/workflows/:workflow_id/domains", requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, "workflow.read"), applicationProjectAccess(deps), domainAPI.ownerOnly, domainAPI.workflowDomains)
	protected.DELETE("/applications/:id/domain", auditAction(deps.Audits, deps.Logger, "application.domain.release", "application"), requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, "application.update"), applicationProjectAccess(deps), domainAPI.ownerOnly, domainAPI.change)
	protected.POST("/applications/:id/domain/retry", auditAction(deps.Audits, deps.Logger, "application.domain.retry", "application"), requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, "application.update"), applicationProjectAccess(deps), domainAPI.ownerOnly, domainAPI.change)
	protected.PUT("/applications/:id/lifetime", auditAction(deps.Audits, deps.Logger, "application.lifetime.update", "application"), requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, "application.update"), applicationProjectAccess(deps), domainAPI.ownerOnly, domainAPI.lifetime)
	protected.POST("/applications", auditAction(deps.Audits, deps.Logger, "application.create", "application"), requirePermission(deps.Access, deps.Logger, "application.create"), pipelineAPI.createApplication)
	protected.PUT("/applications/:id", auditAction(deps.Audits, deps.Logger, "application.update", "application"), requirePermission(deps.Access, deps.Logger, "application.update"), applicationProjectAccess(deps), pipelineAPI.updateApplication)
	protected.PATCH("/applications/:id/status", auditAction(deps.Audits, deps.Logger, "application.status.update", "application"), requirePermission(deps.Access, deps.Logger, "application.update"), applicationProjectAccess(deps), pipelineAPI.setApplicationStatus)
	protected.DELETE("/applications/:id", auditAction(deps.Audits, deps.Logger, "application.delete", "application"), requirePermission(deps.Access, deps.Logger, "application.delete"), applicationProjectAccess(deps), pipelineAPI.deleteApplication)
	protected.POST("/applications/:id/sync", auditAction(deps.Audits, deps.Logger, "application.sync", "application"), requirePermission(deps.Access, deps.Logger, "application.execute"), applicationProjectAccess(deps), pipelineAPI.syncApplication)
	protected.GET("/applications/:id/artifacts", requirePermission(deps.Access, deps.Logger, "artifact.read"), applicationProjectAccess(deps), artifactAPI.list)
	protected.POST("/applications/:id/artifacts/upload", auditAction(deps.Audits, deps.Logger, "artifact.upload", "artifact"), requirePermission(deps.Access, deps.Logger, "artifact.create"), applicationProjectAccess(deps), artifactAPI.upload)
	protected.POST("/workflows/compose-services", requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.composeServices)
	protected.POST("/applications/:id/compose-file", requirePermission(deps.Access, deps.Logger, "workflow.read"), requirePermission(deps.Access, deps.Logger, "repository.read"), applicationProjectAccess(deps), pipelineAPI.detectComposeFile)
	protected.POST("/applications/:id/delivery-profile", requirePermission(deps.Access, deps.Logger, "workflow.read"), requirePermission(deps.Access, deps.Logger, "repository.read"), applicationProjectAccess(deps), pipelineAPI.detectDeliveryProfile)
	protected.POST("/applications/:id/compose-services", requirePermission(deps.Access, deps.Logger, "workflow.read"), applicationProjectAccess(deps), pipelineAPI.composeServices)
	protected.GET("/applications/:id/instance-environments", requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), applicationProjectAccess(deps), pipelineAPI.instanceEnvironments)
	protected.PUT("/applications/:id/instance-environments", auditAction(deps.Audits, deps.Logger, "application.instance_environments.update", "application"), requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), requirePermission(deps.Access, deps.Logger, "application.update"), requirePermission(deps.Access, deps.Logger, "workflow.read"), applicationProjectAccess(deps), pipelineAPI.updateInstanceEnvironments)
	protected.GET("/applications/:id/workflows", requirePermission(deps.Access, deps.Logger, "workflow.read"), applicationProjectAccess(deps), pipelineAPI.listWorkflows)
	protected.POST("/applications/:id/workflows", auditAction(deps.Audits, deps.Logger, "workflow.create", "release_workflow"), requirePermission(deps.Access, deps.Logger, "workflow.create"), applicationProjectAccess(deps), pipelineAPI.createWorkflow)
	protected.GET("/applications/:id/workflows/:workflow_id", requirePermission(deps.Access, deps.Logger, "workflow.read"), applicationProjectAccess(deps), pipelineAPI.getWorkflow)
	protected.POST("/applications/:id/workflows/:workflow_id/validate", requirePermission(deps.Access, deps.Logger, "workflow.read"), applicationProjectAccess(deps), pipelineAPI.validateWorkflow)
	protected.PUT("/applications/:id/workflows/:workflow_id", auditAction(deps.Audits, deps.Logger, "workflow.update", "release_workflow"), requirePermission(deps.Access, deps.Logger, "workflow.update"), applicationProjectAccess(deps), pipelineAPI.saveWorkflow)
	protected.DELETE("/applications/:id/workflows/:workflow_id", auditAction(deps.Audits, deps.Logger, "workflow.delete", "release_workflow"), requirePermission(deps.Access, deps.Logger, "workflow.delete"), applicationProjectAccess(deps), pipelineAPI.deleteWorkflow)
	protected.GET("/applications/:id/workflows/:workflow_id/repository-refs", requirePermission(deps.Access, deps.Logger, "workflow.read"), applicationProjectAccess(deps), pipelineAPI.listApplicationRefs)
	protected.POST("/applications/:id/workflows/:workflow_id/pipeline-runs", auditAction(deps.Audits, deps.Logger, "pipeline.prepare", "pipeline_run"), requirePermission(deps.Access, deps.Logger, "pipeline_run.execute"), applicationProjectAccess(deps), pipelineAPI.prepareRun)
	protected.GET("/workflows", requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.listWorkflowCatalog)
	protected.POST("/workflows/:id/applications", auditAction(deps.Audits, deps.Logger, "workflow.associate", "release_workflow_template"), requirePermission(deps.Access, deps.Logger, "workflow.read"), requirePermission(deps.Access, deps.Logger, "workflow.create"), requirePermission(deps.Access, deps.Logger, "application.read"), pipelineAPI.linkWorkflowApplications)
	protected.GET("/workflow-templates", requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.listWorkflowTemplates)
	protected.GET("/workflow-presets", requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.listWorkflowPresets)
	protected.GET("/workflow-runtime-versions", requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.listWorkflowRuntimeVersions)
	protected.POST("/workflow-runtime-versions/prepare", auditAction(deps.Audits, deps.Logger, "workflow_runtime.prepare", "workflow_runtime"), requirePermission(deps.Access, deps.Logger, "workflow.execute"), pipelineAPI.prepareWorkflowRuntimeVersion)
	protected.POST("/workflow-templates", auditAction(deps.Audits, deps.Logger, "workflow_template.create", "release_workflow_template"), requirePermission(deps.Access, deps.Logger, "workflow.create"), pipelineAPI.createWorkflowTemplate)
	protected.POST("/workflow-templates/from-preset", auditAction(deps.Audits, deps.Logger, "workflow_template.create_from_preset", "release_workflow_template"), requirePermission(deps.Access, deps.Logger, "workflow.create"), pipelineAPI.createWorkflowTemplateFromPreset)
	protected.POST("/workflow-templates/validate", requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.validateWorkflowTemplate)
	protected.GET("/workflow-templates/:id", requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.getWorkflowTemplate)
	protected.PUT("/workflow-templates/:id", auditAction(deps.Audits, deps.Logger, "workflow_template.update", "release_workflow_template"), requirePermission(deps.Access, deps.Logger, "workflow.update"), pipelineAPI.saveWorkflowTemplate)
	protected.DELETE("/workflow-templates/:id", auditAction(deps.Audits, deps.Logger, "workflow_template.delete", "release_workflow_template"), requirePermission(deps.Access, deps.Logger, "workflow.delete"), pipelineAPI.deleteWorkflowTemplate)
	protected.GET("/build-plans", requirePermission(deps.Access, deps.Logger, "build_plan.read"), pipelineAPI.listBuildPlans)
	protected.POST("/build-plans", auditAction(deps.Audits, deps.Logger, "build_plan.create", "build_plan"), requirePermission(deps.Access, deps.Logger, "build_plan.create"), pipelineAPI.createBuildPlan)
	protected.GET("/build-plans/:id/artifacts", requirePermission(deps.Access, deps.Logger, "artifact.read"), artifactAPI.listBuildPlan)
	protected.POST("/build-plans/:id/applications/:application_id/artifacts/upload", auditAction(deps.Audits, deps.Logger, "artifact.upload", "artifact"), requirePermission(deps.Access, deps.Logger, "artifact.create"), artifactAPI.uploadBuildPlan)
	protected.PUT("/build-plans/:id", auditAction(deps.Audits, deps.Logger, "build_plan.update", "build_plan"), requirePermission(deps.Access, deps.Logger, "build_plan.update"), pipelineAPI.updateBuildPlan)
	protected.PATCH("/build-plans/:id/status", auditAction(deps.Audits, deps.Logger, "build_plan.status.update", "build_plan"), requirePermission(deps.Access, deps.Logger, "build_plan.update"), pipelineAPI.setBuildPlanStatus)
	protected.DELETE("/build-plans/:id", auditAction(deps.Audits, deps.Logger, "build_plan.delete", "build_plan"), requirePermission(deps.Access, deps.Logger, "build_plan.delete"), pipelineAPI.deleteBuildPlan)
	protected.GET("/artifacts/:id", requirePermission(deps.Access, deps.Logger, "artifact.read"), applicationProjectAccess(deps), artifactAPI.get)
	protected.GET("/artifacts/:id/download", requirePermission(deps.Access, deps.Logger, "artifact.read"), applicationProjectAccess(deps), artifactAPI.download)
	protected.POST("/workflows/deployment-script/check", requirePermission(deps.Access, deps.Logger, "workflow.update"), pipelineAPI.checkDeploymentScript)
	protected.GET("/image-registries", requirePermission(deps.Access, deps.Logger, "image_registry.read"), pipelineAPI.listRegistries)
	protected.POST("/image-registries", auditAction(deps.Audits, deps.Logger, "image_registry.create", "image_registry"), requirePermission(deps.Access, deps.Logger, "image_registry.create"), pipelineAPI.createRegistry)
	protected.PUT("/image-registries/:id", auditAction(deps.Audits, deps.Logger, "image_registry.update", "image_registry"), requirePermission(deps.Access, deps.Logger, "image_registry.update"), pipelineAPI.updateRegistry)
	protected.POST("/image-registries/:id/test", auditAction(deps.Audits, deps.Logger, "image_registry.test", "image_registry"), requirePermission(deps.Access, deps.Logger, "image_registry.read"), requirePermission(deps.Access, deps.Logger, "image_registry.execute"), pipelineAPI.testRegistry)
	protected.GET("/image-registries/:id/deployment-options", requirePermission(deps.Access, deps.Logger, "image_registry.read"), requirePermission(deps.Access, deps.Logger, "image_registry.execute"), pipelineAPI.deploymentRegistryOptions)
	protected.POST("/image-registries/test", auditAction(deps.Audits, deps.Logger, "image_registry.test", "image_registry"), requirePermission(deps.Access, deps.Logger, "image_registry.execute"), pipelineAPI.testRegistry)
	protected.POST("/deployment-plans/script/check", requireAnyPermission(deps.Access, deps.Logger, "deployment_plan.create", "deployment_plan.update"), pipelineAPI.checkDeploymentScript)
	protected.GET("/deployment-plans", requirePermission(deps.Access, deps.Logger, "deployment_plan.read"), pipelineAPI.listDeploymentPlans)
	protected.POST("/deployment-plans", auditAction(deps.Audits, deps.Logger, "deployment_plan.create", "deployment_plan"), requirePermission(deps.Access, deps.Logger, "deployment_plan.create"), pipelineAPI.createDeploymentPlan)
	protected.PUT("/deployment-plans/:id", auditAction(deps.Audits, deps.Logger, "deployment_plan.update", "deployment_plan"), requirePermission(deps.Access, deps.Logger, "deployment_plan.update"), pipelineAPI.updateDeploymentPlan)
	protected.PATCH("/deployment-plans/:id/status", auditAction(deps.Audits, deps.Logger, "deployment_plan.status.update", "deployment_plan"), requirePermission(deps.Access, deps.Logger, "deployment_plan.update"), pipelineAPI.setDeploymentPlanStatus)
	protected.DELETE("/deployment-plans/:id", auditAction(deps.Audits, deps.Logger, "deployment_plan.delete", "deployment_plan"), requirePermission(deps.Access, deps.Logger, "deployment_plan.delete"), pipelineAPI.deleteDeploymentPlan)
	protected.GET("/release-plans", requirePermission(deps.Access, deps.Logger, "release_plan.read"), pipelineAPI.listReleasePlans)
	protected.POST("/release-plans", auditAction(deps.Audits, deps.Logger, "release_plan.create", "release_plan"), requirePermission(deps.Access, deps.Logger, "release_plan.create"), pipelineAPI.createReleasePlan)
	protected.GET("/release-plans/:id", requirePermission(deps.Access, deps.Logger, "release_plan.read"), pipelineAPI.getReleasePlan)
	protected.PUT("/release-plans/:id", auditAction(deps.Audits, deps.Logger, "release_plan.update", "release_plan"), requirePermission(deps.Access, deps.Logger, "release_plan.update"), pipelineAPI.updateReleasePlan)
	protected.PUT("/release-plans/:id/configuration", auditAction(deps.Audits, deps.Logger, "release_plan.configuration.update", "release_plan"), requirePermission(deps.Access, deps.Logger, "release_plan.update"), pipelineAPI.saveReleasePlanConfiguration)
	protected.PATCH("/release-plans/:id/status", auditAction(deps.Audits, deps.Logger, "release_plan.status.update", "release_plan"), requirePermission(deps.Access, deps.Logger, "release_plan.update"), pipelineAPI.setReleasePlanStatus)
	protected.DELETE("/release-plans/:id", auditAction(deps.Audits, deps.Logger, "release_plan.delete", "release_plan"), requirePermission(deps.Access, deps.Logger, "release_plan.delete"), pipelineAPI.deleteReleasePlan)
	protected.POST("/release-plans/:id/executions", auditAction(deps.Audits, deps.Logger, "release_plan.execute", "release_plan_execution"), requirePermission(deps.Access, deps.Logger, "release_plan.execute"), pipelineAPI.createReleasePlanExecution)
	protected.PUT("/release-plans/:id/groups/:group_id", auditAction(deps.Audits, deps.Logger, "release_group.update", "release_plan"), requirePermission(deps.Access, deps.Logger, "release_plan.update"), pipelineAPI.updateReleaseGroup)
	protected.GET("/pipeline-runs", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), pipelineAPI.listRuns)
	protected.GET("/pipeline-runs/latest-by-workflow", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), pipelineAPI.latestWorkflowRuns)
	protected.GET("/pipeline-runs/:id", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), applicationProjectAccess(deps), pipelineAPI.getRun)
	protected.GET("/pipeline-runs/:id/tasks", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), applicationProjectAccess(deps), pipelineAPI.listPipelineNodeRuns)
	protected.GET("/pipeline-runs/:id/check-deliveries", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), applicationProjectAccess(deps), pipelineAPI.listCheckDeliveries)
	protected.GET("/pipeline-runs/:id/check-reports", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), applicationProjectAccess(deps), pipelineAPI.listPipelineCheckReports)
	protected.GET("/application-databases/:id/migrations", requirePermission(deps.Access, deps.Logger, "application_database.read"), pipelineAPI.listDatabaseMigrations)
	protected.GET("/application-databases", requirePermission(deps.Access, deps.Logger, "application_database.read"), pipelineAPI.listApplicationDatabases)
	protected.POST("/application-databases/test", auditAction(deps.Audits, deps.Logger, "application_database.test", "application_database"), requirePermission(deps.Access, deps.Logger, "application_database.create"), pipelineAPI.saveApplicationDatabase)
	protected.POST("/application-databases/:id/test", auditAction(deps.Audits, deps.Logger, "application_database.test", "application_database"), requirePermission(deps.Access, deps.Logger, "application_database.update"), pipelineAPI.saveApplicationDatabase)
	protected.POST("/application-databases", auditAction(deps.Audits, deps.Logger, "application_database.create", "application_database"), requirePermission(deps.Access, deps.Logger, "application_database.create"), pipelineAPI.saveApplicationDatabase)
	protected.PUT("/application-databases/:id", auditAction(deps.Audits, deps.Logger, "application_database.update", "application_database"), requirePermission(deps.Access, deps.Logger, "application_database.update"), pipelineAPI.saveApplicationDatabase)
	protected.DELETE("/application-databases/:id", auditAction(deps.Audits, deps.Logger, "application_database.delete", "application_database"), requirePermission(deps.Access, deps.Logger, "application_database.delete"), pipelineAPI.deleteApplicationDatabase)
	protected.GET("/environment-policies/reviewers", requirePermission(deps.Access, deps.Logger, "environment_policy.read"), pipelineAPI.listPolicyReviewers)
	protected.GET("/environment-policies", requirePermission(deps.Access, deps.Logger, "environment_policy.read"), pipelineAPI.listEnvironmentPolicies)
	protected.PUT("/environment-policies/:id", auditAction(deps.Audits, deps.Logger, "environment_policy.update", "environment_policy"), requirePermission(deps.Access, deps.Logger, "environment_policy.update"), pipelineAPI.saveEnvironmentPolicy)
	protected.GET("/delivery-variables", requirePermission(deps.Access, deps.Logger, "delivery_variable.read"), pipelineAPI.listDeliveryVariables)
	protected.GET("/delivery-variables/:id/revisions", requirePermission(deps.Access, deps.Logger, "delivery_variable.read"), pipelineAPI.listDeliveryVariableRevisions)
	protected.GET("/delivery-variables/:id/revisions/:version", requirePermission(deps.Access, deps.Logger, "delivery_variable.read"), pipelineAPI.readDeliveryVariableRevision)
	protected.POST("/delivery-variables/:id/revisions/:version/reveal", auditAction(deps.Audits, deps.Logger, "delivery_variable.reveal", "delivery_variable"), requirePermission(deps.Access, deps.Logger, "delivery_variable.read"), requirePermission(deps.Access, deps.Logger, "delivery_variable.reveal"), pipelineAPI.revealDeliveryVariableRevision)
	protected.POST("/delivery-variables", auditAction(deps.Audits, deps.Logger, "delivery_variable.create", "delivery_variable"), requirePermission(deps.Access, deps.Logger, "delivery_variable.create"), pipelineAPI.saveDeliveryVariable)
	protected.PUT("/delivery-variables/:id", auditAction(deps.Audits, deps.Logger, "delivery_variable.update", "delivery_variable"), requirePermission(deps.Access, deps.Logger, "delivery_variable.update"), pipelineAPI.saveDeliveryVariable)
	protected.DELETE("/delivery-variables/:id", auditAction(deps.Audits, deps.Logger, "delivery_variable.delete", "delivery_variable"), requirePermission(deps.Access, deps.Logger, "delivery_variable.delete"), pipelineAPI.deleteDeliveryVariable)
	protected.GET("/pipeline-runs/:id/logs", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), applicationProjectAccess(deps), pipelineAPI.listRunLogs)
	protected.GET("/pipeline-runs/:id/logs/ws", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), applicationProjectAccess(deps), pipelineAPI.streamRunLogs)
	protected.POST("/pipeline-runs/:id/execute", auditAction(deps.Audits, deps.Logger, "workflow_run.execute", "pipeline_run"), requirePermission(deps.Access, deps.Logger, "pipeline_run.execute"), applicationProjectAccess(deps), pipelineAPI.executeRun)
	protected.POST("/pipeline-runs/:id/stop", auditAction(deps.Audits, deps.Logger, "workflow_run.stop", "pipeline_run"), requirePermission(deps.Access, deps.Logger, "pipeline_run.execute"), applicationProjectAccess(deps), pipelineAPI.stopRun)
	protected.GET("/pipeline-runs/:id/retry-options", requirePermission(deps.Access, deps.Logger, "pipeline_run.read"), applicationProjectAccess(deps), pipelineAPI.listRetryRunOptions)
	protected.POST("/pipeline-runs/:id/retry", auditAction(deps.Audits, deps.Logger, "workflow_run.retry", "pipeline_run"), requirePermission(deps.Access, deps.Logger, "pipeline_run.execute"), applicationProjectAccess(deps), pipelineAPI.retryRun)
	protected.POST("/pipeline-runs/:id/advance", auditAction(deps.Audits, deps.Logger, "workflow_run.advance", "pipeline_run"), requirePermission(deps.Access, deps.Logger, "pipeline_run.execute"), applicationProjectAccess(deps), pipelineAPI.advanceRun)
	protected.POST("/pipeline-runs/:id/approve", auditAction(deps.Audits, deps.Logger, "workflow_run.approve", "pipeline_run"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentReview), applicationProjectAccess(deps), pipelineAPI.approveRun)
	protected.POST("/pipeline-runs/:id/reject", auditAction(deps.Audits, deps.Logger, "workflow_run.reject", "pipeline_run"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentReview), applicationProjectAccess(deps), pipelineAPI.rejectRun)

	clusterAPI := clusterHandler{docker: deps.Docker, kube: deps.Kubernetes, access: deps.Access, logger: deps.Logger}
	registerProgressiveDelivery(protected, deps, clusterAPI)
	protected.GET("/docker/endpoints", requirePermission(deps.Access, deps.Logger, access.PermissionClusterRead), clusterAPI.listDockerEndpoints)
	protected.POST("/docker/endpoints/test", auditAction(deps.Audits, deps.Logger, "docker.endpoint.test_input", "docker_endpoint"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterExecute), clusterAPI.testDockerSSH)
	protected.POST("/docker/endpoints", auditAction(deps.Audits, deps.Logger, "docker.endpoint.create", "docker_endpoint"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterCreate), clusterAPI.createDockerEndpoint)
	protected.PUT("/docker/endpoints/:id", auditAction(deps.Audits, deps.Logger, "docker.endpoint.update", "docker_endpoint"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), clusterAPI.updateDockerEndpoint)
	protected.PATCH("/docker/endpoints/:id/name", auditAction(deps.Audits, deps.Logger, "docker.endpoint.rename", "docker_endpoint"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), clusterAPI.renameDockerEndpoint)
	protected.PATCH("/docker/endpoints/:id/status", auditAction(deps.Audits, deps.Logger, "docker.endpoint.status.update", "docker_endpoint"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), clusterAPI.setDockerStatus)
	protected.POST("/docker/endpoints/:id/ping", auditAction(deps.Audits, deps.Logger, "docker.endpoint.test", "docker_endpoint"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterExecute), clusterAPI.pingDocker)
	protected.GET("/docker/endpoints/:id/containers", requirePermission(deps.Access, deps.Logger, access.PermissionClusterRead), clusterAPI.listContainers)
	containerLogsAPI := containerLogHandler{docker: deps.Docker, audits: deps.Audits, logger: deps.Logger, streamAuth: func(c *gin.Context) func() bool { return streamAuthorization(deps, c, access.PermissionClusterRead) }}
	protected.GET("/docker/endpoints/:id/containers/:container_id/logs/ws", requirePermission(deps.Access, deps.Logger, access.PermissionClusterRead), containerLogsAPI.stream)

	resourceReads := kube.ResourceReadPermissions()
	kubernetesReads := append([]string{access.PermissionClusterRead}, resourceReads...)
	protected.GET("/kubernetes/clusters", requireAnyPermission(deps.Access, deps.Logger, clusterListPermissions...), clusterAPI.listKubernetesClusters)
	protected.GET("/kubernetes/clusters/connection-statuses", requireAnyPermission(deps.Access, deps.Logger, clusterListPermissions...), clusterAPI.kubernetesConnectionStatuses)
	protected.POST("/kubernetes/clusters/test", auditAction(deps.Audits, deps.Logger, "kubernetes.cluster.test_input", "kubernetes_cluster"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterExecute), clusterAPI.testKubernetesCluster)
	protected.POST("/kubernetes/clusters", auditAction(deps.Audits, deps.Logger, "kubernetes.cluster.create", "kubernetes_cluster"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterCreate), clusterAPI.createKubernetesCluster)
	protected.PUT("/kubernetes/clusters/:id", auditAction(deps.Audits, deps.Logger, "kubernetes.cluster.update", "kubernetes_cluster"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), clusterAPI.updateKubernetesCluster)
	protected.PUT("/kubernetes/clusters/:id/hosts", auditAction(deps.Audits, deps.Logger, "kubernetes.cluster.hosts.update", "kubernetes_cluster"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), clusterAPI.setKubernetesHosts)
	protected.PATCH("/kubernetes/clusters/:id/status", auditAction(deps.Audits, deps.Logger, "kubernetes.cluster.status.update", "kubernetes_cluster"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), clusterAPI.setKubernetesStatus)
	protected.POST("/kubernetes/clusters/:id/ping", auditAction(deps.Audits, deps.Logger, "kubernetes.cluster.test", "kubernetes_cluster"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterExecute), clusterAPI.pingKubernetes)
	protected.GET("/kubernetes/clusters/:id/namespaces", requireAnyPermission(deps.Access, deps.Logger, kubernetesReads...), clusterAPI.listNamespaces)
	protected.GET("/kubernetes/clusters/:id/pods", requirePermission(deps.Access, deps.Logger, access.PermissionClusterRead), clusterAPI.listPods)
	protected.GET("/kubernetes/clusters/:id/deployments", requirePermission(deps.Access, deps.Logger, access.PermissionClusterRead), clusterAPI.listDeployments)
	registerIngressProxy(protected, deps)
	k8sResourcePath := "/kubernetes/clusters/:id/resources/:resource"
	protected.GET("/kubernetes/clusters/:id/overview", requireAnyPermission(deps.Access, deps.Logger, resourceReads...), clusterAPI.overview(deps.Access))
	protected.GET("/kubernetes/clusters/:id/topology", requirePermission(deps.Access, deps.Logger, "kubernetes.node.read"), clusterAPI.topology(deps.Access))
	protected.GET("/kubernetes/clusters/:id/watch", requireAnyPermission(deps.Access, deps.Logger, resourceReads...), streamKubernetesResources(deps))
	protected.GET("/kubernetes/clusters/:id/nodes/:name/metrics", requirePermission(deps.Access, deps.Logger, "kubernetes.node.read"), clusterAPI.nodeHistory(deps.Access))
	protected.POST("/kubernetes/clusters/:id/node-joins", auditAction(deps.Audits, deps.Logger, "kubernetes.node.join", "kubernetes_node"), requirePermission(deps.Access, deps.Logger, "kubernetes.node.create"), clusterAPI.nodeJoin)
	protected.DELETE("/kubernetes/clusters/:id/node-joins/:join", auditAction(deps.Audits, deps.Logger, "kubernetes.node.join.revoke", "kubernetes_node"), requirePermission(deps.Access, deps.Logger, "kubernetes.node.create"), clusterAPI.nodeJoinRevoke)
	protected.DELETE("/kubernetes/clusters/:id/nodes/:name", auditAction(deps.Audits, deps.Logger, "kubernetes.node.delete", "kubernetes_node"), requirePermission(deps.Access, deps.Logger, "kubernetes.node.delete"), clusterAPI.nodeDelete)
	protected.GET(k8sResourcePath, requireKubernetesResource(deps.Access, deps.Logger, "read"), clusterAPI.resourceList)
	protected.GET(k8sResourcePath+"/:name", requireKubernetesResource(deps.Access, deps.Logger, "read"), clusterAPI.resourceGet)
	protected.GET(k8sResourcePath+"/:name/events", requireKubernetesResource(deps.Access, deps.Logger, "read"), clusterAPI.resourceEvents)
	protected.GET(k8sResourcePath+"/:name/diagnostics", requireKubernetesResource(deps.Access, deps.Logger, "read"), clusterAPI.resourceDiagnostics)
	protected.GET(k8sResourcePath+"/:name/revisions/:revision", requireKubernetesResource(deps.Access, deps.Logger, "read"), clusterAPI.deploymentRevisionManifest)
	protected.GET(k8sResourcePath+"/:name/secret", auditAction(deps.Audits, deps.Logger, "kubernetes.secret.reveal", "kubernetes_resource"), requireKubernetesResource(deps.Access, deps.Logger, "read"), requirePermission(deps.Access, deps.Logger, "kubernetes.secret.read"), clusterAPI.resourceReveal)
	protected.POST(k8sResourcePath+"/:name", auditAction(deps.Audits, deps.Logger, "kubernetes.resource.create", "kubernetes_resource"), requireKubernetesResource(deps.Access, deps.Logger, "create"), clusterAPI.resourceSave)
	protected.PATCH(k8sResourcePath+"/:name", auditAction(deps.Audits, deps.Logger, "kubernetes.resource.update", "kubernetes_resource"), requireKubernetesResource(deps.Access, deps.Logger, "update"), clusterAPI.resourceSave)
	protected.POST(k8sResourcePath+"/:name/validate", auditAction(deps.Audits, deps.Logger, "kubernetes.resource.validate", "kubernetes_resource"), requireKubernetesResource(deps.Access, deps.Logger, "update"), clusterAPI.resourceValidate)
	protected.POST(k8sResourcePath+"/:name/validate-create", auditAction(deps.Audits, deps.Logger, "kubernetes.resource.create.validate", "kubernetes_resource"), requireKubernetesResource(deps.Access, deps.Logger, "create"), clusterAPI.resourceValidateCreate)
	protected.DELETE(k8sResourcePath+"/:name", auditAction(deps.Audits, deps.Logger, "kubernetes.resource.delete", "kubernetes_resource"), requireKubernetesResource(deps.Access, deps.Logger, "delete"), clusterAPI.resourceDelete)
	protected.POST(k8sResourcePath+"/:name/actions", auditAction(deps.Audits, deps.Logger, "kubernetes.resource.execute", "kubernetes_resource"), requireKubernetesResource(deps.Access, deps.Logger, "execute"), clusterAPI.resourceAction)
	k8sLogsAPI := kubernetesLogHandler{kube: deps.Kubernetes, logger: deps.Logger, audits: deps.Audits, streamAuth: func(c *gin.Context) func() bool { return streamAuthorization(deps, c, "kubernetes.workload.read") }}
	protected.GET("/kubernetes/clusters/:id/namespaces/:namespace/pods/:pod/containers/:container/logs/ws", requirePermission(deps.Access, deps.Logger, "kubernetes.workload.read"), k8sLogsAPI.stream)

	hostAPI := hostHandler{service: deps.Hosts, logger: deps.Logger}
	protected.GET("/hosts", requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead), hostAPI.list)
	protected.GET("/hosts/workflows", requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead), requirePermission(deps.Access, deps.Logger, "workflow.read"), pipelineAPI.listHostWorkflows)
	protected.GET("/hosts/statuses", requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead), hostAPI.listStatuses)
	protected.GET("/hosts/:id", requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead), hostAPI.get)
	readBandwidth := requirePermission(deps.Access, deps.Logger, access.PermissionClusterRead)
	manageBandwidth := requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate)
	executeBandwidth := requirePermission(deps.Access, deps.Logger, access.PermissionClusterExecute)
	protected.GET("/hosts/bandwidth", readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidthHosts)
	protected.GET("/hosts/bandwidth/pools", readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidthPool)
	protected.POST("/hosts/bandwidth/pools", auditAction(deps.Audits, deps.Logger, "host.bandwidth.pool.create", "host_bandwidth_pool"), readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidthPool)
	protected.PUT("/hosts/bandwidth/pools/:id", auditAction(deps.Audits, deps.Logger, "host.bandwidth.pool.update", "host_bandwidth_pool"), readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidthPool)
	protected.DELETE("/hosts/bandwidth/pools/:id", auditAction(deps.Audits, deps.Logger, "host.bandwidth.pool.delete", "host_bandwidth_pool"), readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidthPool)
	protected.POST("/hosts/bandwidth/pools/:id/members", auditAction(deps.Audits, deps.Logger, "host.bandwidth.pool.members", "host_bandwidth_pool"), readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidthPool)
	protected.GET("/hosts/:id/bandwidth", readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidth)
	protected.GET("/hosts/:id/bandwidth/network", readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidthNetwork)
	protected.PUT("/hosts/:id/bandwidth", auditAction(deps.Audits, deps.Logger, "host.bandwidth.update", "host"), readBandwidth, manageBandwidth, executeBandwidth, hostAPI.bandwidth)
	protected.GET("/hosts/:id/resources", requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead), hostAPI.resources)
	protected.POST("/hosts/:id/ping", auditAction(deps.Audits, deps.Logger, "host.ping", "host"), requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterExecute, access.PermissionDeploymentExecute), hostAPI.ping)
	protected.POST("/hosts/test", auditAction(deps.Audits, deps.Logger, "host.test", "host"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterExecute), hostAPI.test)
	protected.POST("/hosts/:id/test", auditAction(deps.Audits, deps.Logger, "host.test", "host"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterExecute), hostAPI.testExisting)
	protected.POST("/hosts", auditAction(deps.Audits, deps.Logger, "host.create", "host"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterCreate), hostAPI.create)
	protected.PUT("/hosts/:id", auditAction(deps.Audits, deps.Logger, "host.update", "host"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), hostAPI.update)
	protected.PATCH("/hosts/:id/status", auditAction(deps.Audits, deps.Logger, "host.status.update", "host"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterUpdate), hostAPI.setStatus)
	protected.DELETE("/hosts/:id", auditAction(deps.Audits, deps.Logger, "host.delete", "host"), requirePermission(deps.Access, deps.Logger, access.PermissionClusterDelete), hostAPI.remove)

	deploymentAPI := deploymentHandler{service: deps.Deployments, logger: deps.Logger, access: deps.Access, pipelines: deps.Pipelines}
	environmentAPI := environmentHandler{service: deps.Environments, hosts: deps.Hosts, logger: deps.Logger}
	protected.GET("/environments", requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead), environmentAPI.list)
	protected.GET("/environments/:id", requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterRead, access.PermissionDeploymentRead), environmentAPI.get)
	protected.POST("/environments", auditAction(deps.Audits, deps.Logger, "environment.create", "environment"), requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterCreate, access.PermissionDeploymentCreate), environmentAPI.create)
	protected.PUT("/environments/:id", auditAction(deps.Audits, deps.Logger, "environment.update", "environment"), requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterUpdate, access.PermissionDeploymentUpdate), environmentAPI.update)
	protected.PATCH("/environments/:id", auditAction(deps.Audits, deps.Logger, "environment.profile.update", "environment"), requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterUpdate, access.PermissionDeploymentUpdate), environmentAPI.updateProfile)
	protected.PUT("/environments/:id/hosts", auditAction(deps.Audits, deps.Logger, "environment.hosts.update", "environment"), requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterUpdate, access.PermissionDeploymentUpdate), environmentAPI.replaceHosts)
	protected.PATCH("/environments/:id/status", auditAction(deps.Audits, deps.Logger, "environment.status.update", "environment"), requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterUpdate, access.PermissionDeploymentUpdate), environmentAPI.setStatus)
	protected.DELETE("/environments/:id", auditAction(deps.Audits, deps.Logger, "environment.delete", "environment"), requireAnyPermission(deps.Access, deps.Logger, access.PermissionClusterDelete, access.PermissionDeploymentDelete), environmentAPI.remove)
	protected.GET("/deployments", requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), deploymentAPI.list)
	protected.GET("/deployments/locations", requirePermission(deps.Access, deps.Logger, "application.read"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), deploymentAPI.locations)
	protected.POST("/deployments/:id/rollback", auditAction(deps.Audits, deps.Logger, "deployment.rollback", "deployment"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentExecute), deploymentAPI.rollback)
	protected.GET("/deployments/:id/rollback-preview", requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), deploymentAPI.rollbackPreview)
	protected.GET("/deployments/:id/runtime", requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), deploymentAPI.runtimeState)
	protected.GET("/deployments/:id/observation", requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), deploymentAPI.locationObservation)
	protected.GET("/deployments/:id/runtime/configuration", requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), deploymentAPI.runtimeConfiguration)
	protected.PUT("/deployments/:id/runtime/configuration", auditAction(deps.Audits, deps.Logger, "deployment.runtime.configuration.update", "deployment"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentUpdate), deploymentAPI.saveRuntimeConfiguration)
	protected.POST("/deployments/:id/runtime/restart", auditAction(deps.Audits, deps.Logger, "deployment.runtime.restart", "deployment"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentExecute), deploymentAPI.restart)
	protected.POST("/deployments/:id/runtime/stop", auditAction(deps.Audits, deps.Logger, "deployment.runtime.stop", "deployment"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentExecute), deploymentAPI.stop)
	protected.GET("/deployments/:id/runtime/containers/:container_id/preview", requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), deploymentAPI.containerControlPreview)
	for _, action := range []string{"restart", "stop", "recreate"} {
		protected.POST("/deployments/:id/runtime/containers/:container_id/"+action, auditAction(deps.Audits, deps.Logger, "deployment.container."+action, "docker_container"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentRead), requirePermission(deps.Access, deps.Logger, deployment.ContainerControlPermission(action)), func(c *gin.Context) { deploymentAPI.containerControl(c, action) })
	}
	protected.POST("/deployments/:id/runtime/scale", auditAction(deps.Audits, deps.Logger, "deployment.runtime.scale", "deployment"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentExecute), deploymentAPI.scale)
	protected.DELETE("/deployments/:id/runtime", auditAction(deps.Audits, deps.Logger, "deployment.runtime.remove", "deployment"), requirePermission(deps.Access, deps.Logger, access.PermissionDeploymentExecute), deploymentAPI.removeRuntime)

	terminalAPI := terminalHandler{service: deps.Terminal, audits: deps.Audits, logger: deps.Logger, streamAuth: func(c *gin.Context) func() bool { return streamAuthorization(deps, c, access.PermissionTerminalOpen) }}
	protected.GET("/terminals/docker/:endpoint_id/containers/:container_id/ws", requirePermission(deps.Access, deps.Logger, access.PermissionTerminalOpen), terminalAPI.docker)
	protected.GET("/terminals/kubernetes/:cluster_id/namespaces/:namespace/pods/:pod/containers/:container/ws", requirePermission(deps.Access, deps.Logger, access.PermissionTerminalOpen), terminalAPI.kubernetes)
	hostTerminalAPI := terminalHandler{service: deps.Terminal, hosts: deps.Hosts, audits: deps.Audits, logger: deps.Logger, streamAuth: func(c *gin.Context) func() bool {
		return streamAuthorization(deps, c, access.PermissionHostTerminalOpen)
	}}
	protected.GET("/terminals/hosts/:host_id/ws", requirePermission(deps.Access, deps.Logger, access.PermissionHostTerminalOpen), hostTerminalAPI.host)
	registerTerminalFiles(protected, deps)

	configurationAPI := configurationHandler{service: deps.Configurations, logger: deps.Logger}
	settingsAPI := settingsHandler{service: deps.Configurations, loginLimiter: deps.LoginLimiter, authConfig: deps.AuthConfig, retention: deps.LogRetention, runtimeLogs: deps.RuntimeLogs, repositories: deps.Repositories, artifacts: deps.Artifacts, logger: deps.Logger}
	// 只返回非敏感的全局显示开关，普通登录用户也需要读取顶部入口状态。
	protected.GET("/settings/github-logo", settingsAPI.githubLogo)
	protected.PUT("/settings/github-logo", auditAction(deps.Audits, deps.Logger, "settings.github_logo.update", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), settingsAPI.updateGitHubLogo)
	// 交付控制入口的显示开关同样只需登录即可读取，修改仍要求平台配置权限。
	protected.GET("/settings/delivery-controls-menu", settingsAPI.deliveryControlsMenu)
	protected.PUT("/settings/delivery-controls-menu", auditAction(deps.Audits, deps.Logger, "settings.delivery_controls_menu.update", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), settingsAPI.updateDeliveryControlsMenu)
	protected.GET("/settings/builtin-variables", requireAnyPermission(deps.Access, deps.Logger, access.PermissionConfigRead, "application.read", "workflow.read", "build_plan.read", "deployment_plan.read"), settingsAPI.builtinVariables)
	protected.GET("/settings/login-lockout", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), settingsAPI.loginLockout)
	protected.PUT("/settings/login-lockout", auditAction(deps.Audits, deps.Logger, "settings.login_lockout.update", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), settingsAPI.updateLoginLockout)
	protected.GET("/settings/runtime-logging", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), settingsAPI.runtimeLogging)
	protected.PUT("/settings/runtime-logging", auditAction(deps.Audits, deps.Logger, "settings.runtime_logging.update", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), settingsAPI.updateRuntimeLogging)
	protected.GET("/settings/log-retention", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), settingsAPI.logRetention)
	protected.PUT("/settings/log-retention", auditAction(deps.Audits, deps.Logger, "settings.log_retention.update", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), settingsAPI.updateLogRetention)
	protected.POST("/settings/log-retention/cleanup", auditAction(deps.Audits, deps.Logger, "settings.log_retention.cleanup", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigExecute), settingsAPI.cleanupLogs)
	protected.GET("/settings/runtime-directories", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), settingsAPI.runtimeDirectories)
	protected.PUT("/settings/runtime-directories", auditAction(deps.Audits, deps.Logger, "settings.runtime_directories.update", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), settingsAPI.updateRuntimeDirectories)
	protected.POST("/settings/runtime-directories/cleanup-workspaces", auditAction(deps.Audits, deps.Logger, "settings.repository_workspaces.cleanup", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigExecute), settingsAPI.cleanupRepositoryWorkspaces)
	protected.POST("/settings/runtime-directories/cleanup-builds", auditAction(deps.Audits, deps.Logger, "settings.builds.cleanup", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigExecute), settingsAPI.cleanupBuilds)
	protected.POST("/settings/runtime-directories/cleanup-cache", auditAction(deps.Audits, deps.Logger, "settings.repository_cache.cleanup", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigExecute), settingsAPI.cleanupRepositoryCache)
	protected.POST("/settings/runtime-directories/cleanup-artifacts", auditAction(deps.Audits, deps.Logger, "settings.local_artifacts.cleanup", "settings"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigExecute), settingsAPI.cleanupLocalArtifacts)
	protected.GET("/configurations", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), configurationAPI.list)
	protected.POST("/configurations", auditAction(deps.Audits, deps.Logger, "configuration.create", "configuration"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigCreate), configurationAPI.create)
	protected.PUT("/configurations/:id", auditAction(deps.Audits, deps.Logger, "configuration.update", "configuration"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), configurationAPI.update)
	protected.PATCH("/configurations/:id/status", auditAction(deps.Audits, deps.Logger, "configuration.status.update", "configuration"), requirePermission(deps.Access, deps.Logger, access.PermissionConfigUpdate), configurationAPI.setStatus)
	protected.GET("/configurations/:id/revisions", requirePermission(deps.Access, deps.Logger, access.PermissionConfigRead), configurationAPI.revisions)

	notificationAPI := notificationHandler{service: deps.Notifications, logger: deps.Logger}
	protected.GET("/notification-channels", requirePermission(deps.Access, deps.Logger, access.PermissionNotificationRead), notificationAPI.listChannels)
	protected.POST("/notification-channels", auditAction(deps.Audits, deps.Logger, "notification.channel.create", "notification_channel"), requirePermission(deps.Access, deps.Logger, access.PermissionNotificationCreate), notificationAPI.createChannel)
	protected.PUT("/notification-channels/:id", auditAction(deps.Audits, deps.Logger, "notification.channel.update", "notification_channel"), requirePermission(deps.Access, deps.Logger, access.PermissionNotificationUpdate), notificationAPI.updateChannel)
	protected.PATCH("/notification-channels/:id/status", auditAction(deps.Audits, deps.Logger, "notification.channel.status.update", "notification_channel"), requirePermission(deps.Access, deps.Logger, access.PermissionNotificationUpdate), notificationAPI.setChannelStatus)
	protected.POST("/notification-channels/:id/test", auditAction(deps.Audits, deps.Logger, "notification.channel.test", "notification"), requirePermission(deps.Access, deps.Logger, access.PermissionNotificationExecute), notificationAPI.testChannel)
	protected.GET("/notifications", requirePermission(deps.Access, deps.Logger, access.PermissionNotificationRead), notificationAPI.list)

	monitorAPI := monitorHandler{service: deps.Monitors, logger: deps.Logger}
	protected.GET("/monitor-rules", requirePermission(deps.Access, deps.Logger, access.PermissionMonitorRead), monitorAPI.list)
	protected.POST("/monitor-rules", auditAction(deps.Audits, deps.Logger, "monitor.rule.create", "monitor_rule"), requirePermission(deps.Access, deps.Logger, access.PermissionMonitorCreate), monitorAPI.create)
	protected.PUT("/monitor-rules/:id", auditAction(deps.Audits, deps.Logger, "monitor.rule.update", "monitor_rule"), requirePermission(deps.Access, deps.Logger, access.PermissionMonitorUpdate), monitorAPI.update)
	protected.PATCH("/monitor-rules/:id/status", auditAction(deps.Audits, deps.Logger, "monitor.rule.status.update", "monitor_rule"), requirePermission(deps.Access, deps.Logger, access.PermissionMonitorUpdate), monitorAPI.setStatus)
	protected.GET("/monitor-rules/:id/checks", requirePermission(deps.Access, deps.Logger, access.PermissionMonitorRead), monitorAPI.checks)

	schedulerAPI := schedulerHandler{service: deps.Scheduler, logger: deps.Logger}
	protected.GET("/schedules", requirePermission(deps.Access, deps.Logger, access.PermissionSchedulerRead), schedulerAPI.list)
	protected.POST("/schedules", auditAction(deps.Audits, deps.Logger, "scheduler.create", "schedule"), requirePermission(deps.Access, deps.Logger, access.PermissionSchedulerCreate), schedulerAPI.create)
	protected.PUT("/schedules/:id", auditAction(deps.Audits, deps.Logger, "scheduler.update", "schedule"), requirePermission(deps.Access, deps.Logger, access.PermissionSchedulerUpdate), schedulerAPI.update)
	protected.PATCH("/schedules/:id/status", auditAction(deps.Audits, deps.Logger, "scheduler.status.update", "schedule"), requirePermission(deps.Access, deps.Logger, access.PermissionSchedulerUpdate), schedulerAPI.setStatus)

	taskAPI := taskHandler{service: deps.Tasks, logger: deps.Logger}
	protected.GET("/tasks", requirePermission(deps.Access, deps.Logger, access.PermissionTaskRead), taskAPI.list)
	protected.GET("/tasks/:id", requirePermission(deps.Access, deps.Logger, access.PermissionTaskRead), taskAPI.get)
	protected.POST("/tasks/:id/cancel", auditAction(deps.Audits, deps.Logger, "task.cancel", "task"), requirePermission(deps.Access, deps.Logger, access.PermissionTaskExecute), taskAPI.cancel)
	protected.POST("/tasks/:id/retry", auditAction(deps.Audits, deps.Logger, "task.retry", "task"), requirePermission(deps.Access, deps.Logger, access.PermissionTaskExecute), taskAPI.retry)
	router.NoRoute(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusNotFound, errorResponse{
			Code: "not_found", Message: "请求的资源不存在", RequestID: requestIDFrom(c),
		})
	})
	return router
}
