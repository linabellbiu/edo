package access

import "testing"

func TestPermissionCatalogUsesReadableFineGrainedActions(t *testing.T) {
	seen := make(map[string]struct{})
	for _, item := range Catalog() {
		if item.Code == "" || item.Group == "" || item.Description == "" || item.Resource == "" ||
			item.ResourceName == "" || item.Action == "" || item.ActionName == "" || item.Name == "" {
			t.Fatalf("权限目录存在不可读或不完整的元数据: %+v", item)
		}
		if _, ok := seen[item.Code]; ok {
			t.Fatalf("权限目录存在重复权限: %s", item.Code)
		}
		seen[item.Code] = struct{}{}
		if item.Action == "manage" || item.Action == "run" {
			t.Fatalf("权限目录仍包含聚合动作: %+v", item)
		}
	}

	for legacy := range LegacyPermissionExpansions {
		if _, ok := seen[legacy]; ok {
			t.Fatalf("旧权限不应出现在权限目录: %s", legacy)
		}
		if IsKnown(legacy) {
			t.Fatalf("运行时不得接受旧权限: %s", legacy)
		}
		if len(ExpandLegacyPermission(legacy)) == 0 {
			t.Fatalf("旧权限缺少迁移目标: %s", legacy)
		}
	}
}

func TestPermissionCatalogContainsOnlyImplementedCapabilities(t *testing.T) {
	// 这份清单与 router.go 的受保护路由逐项审计。聚合资源（例如持续交付）
	// 可以由同一权限保护多个实体，但不能加入当前没有 API 的幽灵动作。
	want := []string{
		PermissionSystemRead,
		PermissionUserRead, PermissionUserCreate, PermissionUserUpdate, PermissionUserDelete, PermissionUserPasswordReset,
		PermissionRoleRead, PermissionRoleCreate, PermissionRoleUpdate, PermissionRoleDelete,
		PermissionDepartmentRead, PermissionDepartmentCreate, PermissionDepartmentUpdate, PermissionDepartmentDelete,
		PermissionAuditRead,
		PermissionIdentityRead, PermissionIdentityCreate, PermissionIdentityUpdate,
		PermissionRepositoryRead, PermissionRepositoryCreate, PermissionRepositoryUpdate, PermissionRepositoryDelete,
		PermissionRepositoryExecute,
		PermissionCredentialRead, PermissionCredentialSecretRead, PermissionCredentialCreate, PermissionCredentialUpdate, PermissionCredentialDelete,
		PermissionDNSRead, PermissionDNSCreate, PermissionDNSUpdate, PermissionDNSDelete, PermissionDNSExecute,
		PermissionDeploymentRead, PermissionDeploymentCreate, PermissionDeploymentUpdate, PermissionDeploymentDelete,
		PermissionDeploymentExecute, PermissionDeploymentReview,
		PermissionContainerRestart, PermissionContainerStop, PermissionContainerRecreate,
		PermissionClusterRead, PermissionClusterCreate, PermissionClusterUpdate, PermissionClusterDelete, PermissionClusterExecute,
		PermissionK3sUninstall,
		PermissionTerminalOpen, PermissionHostTerminalOpen, PermissionTerminalFileRead, PermissionTerminalFileUpload, PermissionTerminalFileEdit,
		PermissionTaskRead, PermissionTaskExecute,
		PermissionConfigRead, PermissionConfigCreate, PermissionConfigUpdate, PermissionConfigExecute,
		PermissionNotificationRead, PermissionNotificationCreate, PermissionNotificationUpdate, PermissionNotificationExecute,
		PermissionMonitorRead, PermissionMonitorCreate, PermissionMonitorUpdate, PermissionMonitorExecute,
		PermissionSchedulerRead, PermissionSchedulerCreate, PermissionSchedulerUpdate,
	}

	want = append(want, "organization.read", "organization.update", "project.read", "project.create", "project.update", "project.delete", "project.member.update", PermissionProjectResourceMove, PermissionProjectResourceRead, PermissionProjectResourceAssign,
		"application.read", "application.create", "application.update", "application.delete", "application.execute", PermissionApplicationAssign,
		"workflow.read", "workflow.create", "workflow.update", "workflow.delete", "workflow.execute",
		"build_plan.read", "build_plan.create", "build_plan.update", "build_plan.delete",
		"image_registry.read", "image_registry.create", "image_registry.update", "image_registry.execute",
		"deployment_plan.read", "deployment_plan.create", "deployment_plan.update", "deployment_plan.delete",
		"release_plan.read", "release_plan.create", "release_plan.update", "release_plan.delete", "release_plan.execute",
		"pipeline_run.read", "pipeline_run.execute", "artifact.read", "artifact.create")
	want = append(want,
		"sql_change.read", "sql_change.create", "sql_change.update", "sql_change.delete", "sql_change.check", "sql_change.review", "sql_change.execute", "sql_change.skip",
		"delivery_variable.read", "delivery_variable.create", "delivery_variable.update", "delivery_variable.delete", "delivery_variable.execute", "delivery_variable.reveal",
		"application_database.read", "application_database.create", "application_database.update", "application_database.delete", "application_database.execute",
		"environment_policy.read", "environment_policy.update")
	got := make(map[string]struct{}, len(catalog))
	want = append(want, "assistant.read", "assistant.execute", "assistant.platform.read", "assistant.api_key.read", "kubernetes.node.read", "kubernetes.node.create", "kubernetes.node.update", "kubernetes.node.delete",
		"kubernetes.workload.read", "kubernetes.workload.create", "kubernetes.workload.update", "kubernetes.workload.delete", "kubernetes.workload.execute",
		"kubernetes.helm.read", "kubernetes.helm.update", "kubernetes.rollout.read", "kubernetes.rollout.update",
		"kubernetes.config.read", "kubernetes.config.create", "kubernetes.config.update", "kubernetes.config.delete",
		"kubernetes.namespace_policy.read", "kubernetes.namespace_policy.create", "kubernetes.namespace_policy.update", "kubernetes.namespace_policy.delete",
		"kubernetes.service_account.read", "kubernetes.service_account.create", "kubernetes.service_account.update", "kubernetes.service_account.delete",
		"kubernetes.storage.read", "kubernetes.storage.create", "kubernetes.storage.update", "kubernetes.storage.delete",
		"kubernetes.network.read", "kubernetes.network.create", "kubernetes.network.update", "kubernetes.network.delete", "kubernetes.secret.read", "kubernetes.rbac.read", "kubernetes.rbac.update")
	for _, item := range Catalog() {
		got[item.Code] = struct{}{}
	}
	if len(got) != len(want) {
		t.Fatalf("权限目录数量与已实现能力清单不一致: got=%d want=%d", len(got), len(want))
	}
	for _, code := range want {
		if _, ok := got[code]; !ok {
			t.Fatalf("权限目录缺少已实现权限: %s", code)
		}
	}
	for _, item := range Catalog() {
		if item.Code == PermissionAssistantAPIKeyRead && (item.Scope != "platform" || !item.Dangerous) {
			t.Fatal("助手密钥原文必须属于平台敏感权限")
		}
	}
}

func TestPermissionCatalogAlignsWithNavigationFeatures(t *testing.T) {
	allowedGroups := map[string]bool{
		"概览":    true,
		"持续交付":  true,
		"基础设施":  true,
		"Kubernetes": true,
		"组织与项目": true,
		"系统与安全": true,
	}
	byCode := make(map[string]Permission)
	for _, item := range Catalog() {
		if !allowedGroups[item.Group] {
			t.Fatalf("权限分组未对齐导航功能板块: code=%s group=%q", item.Code, item.Group)
		}
		byCode[item.Code] = item
	}
	expectations := map[string]struct{ group, name string }{
		PermissionSystemRead:     {"概览", "查看概览"},
		PermissionConfigRead:     {"系统与安全", "查看系统设置"},
		PermissionIdentityRead:   {"系统与安全", "查看登录方式"},
		PermissionMonitorRead:    {"系统与安全", "查看系统监控"},
		PermissionRoleRead:       {"系统与安全", "查看角色与权限"},
		PermissionAuditRead:      {"系统与安全", "查看审计日志"},
		PermissionUserRead:       {"组织与项目", "查看用户管理"},
		PermissionUserPasswordReset: {"组织与项目", "修改用户密码"},
		PermissionDepartmentRead: {"组织与项目", "查看组织与部门"},
		PermissionCredentialRead: {"持续交付", "查看令牌"},
		"delivery_variable.read": {"持续交付", "查看配置和秘钥"},
		"environment_policy.read": {"持续交付", "查看主机组保护"},
		"pipeline_run.read":      {"持续交付", "查看流水线运行记录"},
		"sql_change.read":        {"持续交付", "查看SQL 变更工单"},
		PermissionDNSRead:        {"基础设施", "查看域名解析"},
		PermissionClusterRead:    {"基础设施", "查看主机与集群"},
	}
	for code, want := range expectations {
		got, ok := byCode[code]
		if !ok {
			t.Fatalf("缺少权限 %s", code)
		}
		if got.Group != want.group || got.Name != want.name {
			t.Fatalf("权限 %s 名称未对齐功能: got=(%q, %q) want=(%q, %q)", code, got.Group, got.Name, want.group, want.name)
		}
	}
}
