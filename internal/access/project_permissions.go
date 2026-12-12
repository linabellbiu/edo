package access

import "strings"

func workspacePermissions() []Permission {
	result := []Permission{
		permission("organization.read", "组织与项目", "organization", "公司资料", "read", "查看", "在「组织与部门」中查看当前公司资料", false),
		permission("organization.update", "组织与项目", "organization", "公司资料", "update", "修改", "在「组织与部门」中修改当前公司资料", false),
		permission("project.read", "组织与项目", "project", "项目空间", "read", "查看", "查看「项目空间」列表与详情", false),
		permission("project.create", "组织与项目", "project", "项目空间", "create", "创建", "创建本部门项目空间", false),
		permission("project.update", "组织与项目", "project", "项目空间", "update", "修改", "修改或停用项目空间", false),
		permission("project.delete", "组织与项目", "project", "项目空间", "delete", "删除", "删除没有业务资源的非默认项目空间", true),
		permission(PermissionProjectDefaultSet, "组织与项目", "project", "项目空间", "set_default", "设为全局默认", "查看全局项目列表并设置未加入普通项目的用户使用的默认项目", true),
		permission("project.member.update", "组织与项目", "project", "项目成员", "members", "管理", "添加或移除项目空间成员，不能授予超过自身的权限", true),
		permission(PermissionProjectResourceRead, "组织与项目", "project", "项目资源", "read", "查看", "查看项目空间下的业务资源及关联状态，不读取凭据内容", false),
		permission(PermissionProjectResourceAssign, "组织与项目", "project", "项目资源关联", "assign", "管理", "移除或恢复项目空间的资源关联，保留资源及运行配置", true),
		permission(PermissionProjectResourceMove, "组织与项目", "project", "项目资源", "move", "移动", "在有权管理的项目空间之间移动业务资源及其依赖，跨部门仅限超级管理员", true),
		permission(PermissionApplicationAssign, "持续交付", "application", "应用跨项目分配", "assign", "管理", "将应用访问分配给其他已授权项目，不改变应用与构建部署资源的归属", true),
	}
	for _, resource := range []struct{ code, name string }{{"application", "应用"}, {"workflow", "流水线"}, {"build_plan", "构建方案"}, {"image_registry", "镜像仓库"}, {"deployment_plan", "部署方案"}, {"release_plan", "发布计划"}, {"pipeline_run", "流水线运行记录"}, {"artifact", "构建制品"}} {
		for _, action := range []struct{ code, name string }{{"read", "查看"}, {"create", "创建"}, {"update", "修改"}, {"delete", "删除"}, {"execute", "执行"}} {
			implemented := map[string]string{"application": "read create update delete execute", "workflow": "read create update delete execute", "build_plan": "read create update delete", "image_registry": "read create execute", "deployment_plan": "read create update delete", "release_plan": "read create update delete execute", "pipeline_run": "read execute", "artifact": "read create"}
			if !strings.Contains(" "+implemented[resource.code]+" ", " "+action.code+" ") {
				continue
			}
			dangerous := action.code == "delete" || action.code == "execute" || ((resource.code == "workflow" || resource.code == "build_plan" || resource.code == "deployment_plan") && (action.code == "create" || action.code == "update"))
			result = append(result, permission(resource.code+"."+action.code, "持续交付", resource.code, resource.name, action.code, action.name, action.name+resource.name, dangerous))
		}
	}
	for _, resource := range []struct{ code, name, actions string }{
		{"node", "集群节点", "read create update delete"},
		{"workload", "工作负载", "read create update delete execute"},
		{"helm", "Helm Chart 发布", "read update"},
		{"rollout", "蓝绿与金丝雀发布", "read update"},
		{"config", "集群配置与命名空间", "read create update delete"},
		{"namespace_policy", "命名空间限制与配额", "read create update delete"},
		{"service_account", "命名空间服务账户", "read create update delete"},
		{"storage", "集群存储", "read create update delete"},
		{"network", "服务与网络", "read create update delete"},
	} {
		for _, action := range strings.Fields(resource.actions) {
			name := map[string]string{"read": "查看", "create": "创建", "update": "修改", "delete": "删除", "execute": "执行"}[action]
			result = append(result, permission("kubernetes."+resource.code+"."+action, "Kubernetes", "kubernetes."+resource.code, resource.name, action, name, name+resource.name, action != "read"))
		}
	}
	result = append(result, permission("kubernetes.secret.read", "Kubernetes", "kubernetes.secret", "集群 Secret 明文", "read", "查看", "查看 Kubernetes Secret 明文内容并记录审计", true))
	result = append(result,
		permission("kubernetes.rbac.read", "Kubernetes", "kubernetes.rbac", "集群访问授权", "read", "查看", "查看角色的集群及命名空间 RBAC 授权范围和同步状态", false),
		permission("kubernetes.rbac.update", "Kubernetes", "kubernetes.rbac", "集群访问授权", "update", "配置", "配置角色的集群 RBAC 映射、启停和授权同步", true),
	)
	for _, action := range []struct{ code, name string }{
		{"read", "查看"}, {"create", "创建"}, {"update", "修改"}, {"delete", "删除"},
		{"check", "重新检查"}, {"review", "审核"}, {"execute", "执行"}, {"skip", "跳过"},
	} {
		result = append(result, permission("sql_change."+action.code, "持续交付", "sql_change", "SQL 变更工单", action.code, action.name, action.name+"项目 SQL 变更工单", action.code != "read"))
	}
	for _, resource := range []struct{ code, name string }{{"delivery_variable", "配置和秘钥"}, {"application_database", "应用数据库"}, {"environment_policy", "主机组保护"}} {
		for _, action := range []struct{ code, name string }{{"read", "查看"}, {"create", "创建"}, {"update", "修改"}, {"delete", "删除"}, {"execute", "使用"}} {
			if resource.code == "environment_policy" && action.code != "read" && action.code != "update" {
				continue
			}
			result = append(result, permission(resource.code+"."+action.code, "持续交付", resource.code, resource.name, action.code, action.name, action.name+resource.name, action.code == "delete" || action.code == "execute" || (resource.code == "environment_policy" && action.code == "update")))
		}
	}
	result = append(result, permission("delivery_variable.reveal", "持续交付", "delivery_variable", "配置和秘钥正文", "reveal", "读取", "读取「配置和秘钥」历史记录和密钥正文并记录审计", true))
	return result
}

func ProjectPermission(code string) bool {
	if code == PermissionAssistantPlatformRead {
		return false
	}
	// 基础设施（域名解析、主机与集群、Kubernetes、终端）与组织/项目管理属于平台级权限，
	// 不依赖项目空间成员资格；仅持续交付业务权限按项目空间隔离。
	prefix, _, _ := strings.Cut(code, ".")
	switch prefix {
	case "sql_change", "delivery_variable", "application_database", "environment_policy", "application", "workflow", "build_plan", "image_registry", "deployment_plan", "release_plan", "pipeline_run", "artifact", "repository", "delivery", "deployment", "task", "notification", "scheduler", "assistant":
		return IsKnown(code)
	}
	return false
}
