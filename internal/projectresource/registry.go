package projectresource

// 固定目录只包含项目资源元数据，不接受客户端表名或字段表达式。
type definition struct {
	kind, label, table, name string
	soft                     bool
}

var definitions = []definition{
	{"application", "应用", "applications", "r.name", true},
	{"repository", "代码仓库", "git_repositories", "r.name", true},
	{"workflow_template", "公共流水线", "release_workflow_templates", "r.name", false},
	{"build_plan", "构建方案", "build_plans", "r.name", true},
	{"image_registry", "镜像仓库", "image_registries", "r.name", false},
	{"deployment_plan", "部署方案", "deployment_plans", "r.name", true},
	{"release_plan", "发布计划", "release_plans", "COALESCE(NULLIF(r.description, ''), r.version)", true},
	{"delivery_variable", "配置与变量", "delivery_variables", "r.name", true},
	{"application_database", "应用数据库", "application_databases", "r.name", true},
	{"environment", "主机组", "environments", "r.name", false},
	{"host", "主机", "hosts", "r.name", false},
	{"cluster", "Kubernetes 集群", "kubernetes_clusters", "r.name", false},
	{"docker_endpoint", "Docker 连接", "docker_endpoints", "r.name", false},
	{"notification_channel", "通知渠道", "notification_channels", "r.name", false},
	{"dns_provider_account", "DNS 厂商账号", "dns_provider_accounts", "r.name", false},
	{"dns_domain", "域名", "dns_domains", "r.name", false},
}

func findDefinition(kind string) (definition, bool) {
	for _, d := range definitions {
		if d.kind == kind {
			return d, true
		}
	}
	return definition{}, false
}

// VisibilityTables 为普通请求提供固定的项目资源入口范围；调用方不能扩展客户端表名。
func VisibilityTables() map[string]string {
	result := make(map[string]string, len(definitions))
	for _, d := range definitions {
		result[d.table] = d.kind
	}
	return result
}
