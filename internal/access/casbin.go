package access

import (
	"errors"
	"fmt"

	casbinmodel "github.com/casbin/casbin/v3/model"
	"github.com/casbin/casbin/v3/persist"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

const (
	userSubjectPrefix = "user:"
	roleSubjectPrefix = "role:"
	// projectMembershipSubject 是项目访问范围的虚拟角色名：
	// g(user, projectMembershipSubject, projectID) 表示“该用户可访问该项目”。
	// 成员资格本身不授予业务动作；继承分组仅用于尚未明确启用独立授权的项目。
	projectMembershipSubject          = "project-member"
	inheritedProjectMembershipSubject = "inherited-project-member"
)

var errReadOnlyPolicyAdapter = errors.New("EDO 权限策略适配器只允许从事务表加载策略")

func newAuthorizationModel() (casbinmodel.Model, error) {
	result := casbinmodel.NewModel()
	definitions := []struct {
		section string
		name    string
		value   string
	}{
		{"r", "r", "sub, perm, project"},
		{"p", "p", "sub, perm, eft, scope"},
		{"g", "g", "_, _, _"},
		{"e", "e", "some(where (p.eft == allow)) && !some(where (p.eft == deny))"},
		// 先匹配权限码，避免为无关策略计算角色和项目关系。
		// 平台角色保持全局；继承授权要求继承成员分组，独立授权要求准确项目和成员资格。
		// 全局个人拒绝不受模式限制。
		{"m", "m", `r.perm == p.perm && ((r.sub == p.sub && (p.scope == "direct" || (p.scope == "project-direct" && r.project != "" && g(r.sub, "` + inheritedProjectMembershipSubject + `", r.project)) || (p.scope == "project:" + r.project && r.project != "" && g(r.sub, "` + projectMembershipSubject + `", r.project)))) || (g(r.sub, p.sub, "") && (p.scope == "platform" || (p.scope == "project" && r.project != "" && g(r.sub, "` + inheritedProjectMembershipSubject + `", r.project)))))`},
	}
	for _, definition := range definitions {
		if !result.AddDef(definition.section, definition.name, definition.value) {
			return nil, fmt.Errorf("初始化 Casbin 模型定义 %s 失败", definition.section)
		}
	}
	return result, nil
}

// policyAdapter 将现有 RBAC 事务表投影为 Casbin 策略。
// 写操作仍由 Service 在同一个 GORM 事务中完成，避免角色元数据和权限策略分裂。
type policyAdapter struct {
	db *gorm.DB
}

func (a *policyAdapter) LoadPolicy(target casbinmodel.Model) error {
	var rolePermissions []model.RolePermission
	if err := a.db.Order("role_id ASC, permission ASC").Find(&rolePermissions).Error; err != nil {
		return fmt.Errorf("加载角色权限策略失败: %w", err)
	}
	for _, item := range rolePermissions {
		if !IsKnown(item.Permission) {
			continue
		}
		// 角色不再区分平台/项目两套主体：同一个角色对平台权限直接生效，
		// 对项目权限则要求用户同时具备项目成员资格。
		scope := "platform"
		if ProjectPermission(item.Permission) {
			scope = "project"
		}
		if err := persist.LoadPolicyArray([]string{
			"p", roleSubject(item.RoleID), item.Permission, string(model.PermissionAllow), scope,
		}, target); err != nil {
			return fmt.Errorf("装载角色权限策略失败: %w", err)
		}
	}

	var userPermissions []model.UserPermission
	if err := a.db.Order("user_id ASC, permission ASC").Find(&userPermissions).Error; err != nil {
		return fmt.Errorf("加载用户权限覆盖失败: %w", err)
	}
	for _, item := range userPermissions {
		scope := "direct"
		if ProjectPermission(item.Permission) && item.Effect != model.PermissionDeny {
			scope = "project-direct"
		}
		if err := persist.LoadPolicyArray([]string{
			"p", userSubject(item.UserID), item.Permission, string(item.Effect), scope,
		}, target); err != nil {
			return fmt.Errorf("装载用户权限覆盖失败: %w", err)
		}
	}

	var assignments []model.UserRole
	if err := a.db.Order("user_id ASC, role_id ASC").Find(&assignments).Error; err != nil {
		return fmt.Errorf("加载用户角色关系失败: %w", err)
	}
	for _, item := range assignments {
		if err := persist.LoadPolicyArray([]string{
			"g", userSubject(item.UserID), roleSubject(item.RoleID), "",
		}, target); err != nil {
			return fmt.Errorf("装载用户角色关系失败: %w", err)
		}
	}
	var members []model.ProjectMember
	if !a.db.Migrator().HasTable(&model.ProjectMember{}) {
		return nil
	}
	if err := database.EffectiveProjectMembers(a.db).Scan(&members).Error; err != nil {
		return fmt.Errorf("加载项目成员策略失败: %w", err)
	}
	var states []model.ProjectAuthorization
	if err := a.db.Find(&states).Error; err != nil {
		return fmt.Errorf("加载项目授权模式失败: %w", err)
	}
	independent := map[string]bool{}
	for _, state := range states {
		independent[state.ProjectID] = true
	}
	memberSet := map[string]bool{}
	for _, item := range members {
		if err := persist.LoadPolicyArray([]string{"g", userSubject(item.UserID), projectMembershipSubject, item.ProjectID}, target); err != nil {
			return fmt.Errorf("装载项目成员策略失败: %w", err)
		}
		memberSet[item.ProjectID+":"+item.UserID] = true
		if !independent[item.ProjectID] {
			if err := persist.LoadPolicyArray([]string{"g", userSubject(item.UserID), inheritedProjectMembershipSubject, item.ProjectID}, target); err != nil {
				return err
			}
		}
	}
	var bindings []model.ProjectMemberRole
	if err := a.db.Find(&bindings).Error; err != nil {
		return fmt.Errorf("加载项目成员角色失败: %w", err)
	}
	rules := map[string][]string{}
	for _, rule := range rolePermissions {
		if ProjectPermission(rule.Permission) {
			rules[rule.RoleID] = append(rules[rule.RoleID], rule.Permission)
		}
	}
	for _, binding := range bindings {
		if !independent[binding.ProjectID] || !memberSet[binding.ProjectID+":"+binding.UserID] {
			continue
		}
		for _, code := range rules[binding.RoleID] {
			if err := persist.LoadPolicyArray([]string{"p", userSubject(binding.UserID), code, string(model.PermissionAllow), "project:" + binding.ProjectID}, target); err != nil {
				return err
			}
		}
	}
	var overrides []model.ProjectMemberPermission
	if err := a.db.Find(&overrides).Error; err != nil {
		return fmt.Errorf("加载项目成员权限例外失败: %w", err)
	}
	for _, item := range overrides {
		if !ProjectPermission(item.Permission) || !independent[item.ProjectID] || !memberSet[item.ProjectID+":"+item.UserID] {
			continue
		}
		if err := persist.LoadPolicyArray([]string{"p", userSubject(item.UserID), item.Permission, string(item.Effect), "project:" + item.ProjectID}, target); err != nil {
			return err
		}
	}
	return nil
}

func (*policyAdapter) SavePolicy(casbinmodel.Model) error {
	return errReadOnlyPolicyAdapter
}

func (*policyAdapter) AddPolicy(string, string, []string) error {
	return errReadOnlyPolicyAdapter
}

func (*policyAdapter) RemovePolicy(string, string, []string) error {
	return errReadOnlyPolicyAdapter
}

func (*policyAdapter) RemoveFilteredPolicy(string, string, int, ...string) error {
	return errReadOnlyPolicyAdapter
}

func userSubject(userID string) string { return userSubjectPrefix + userID }

func roleSubject(roleID string) string { return roleSubjectPrefix + roleID }
