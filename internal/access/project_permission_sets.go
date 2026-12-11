package access

import (
	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
)

// ProjectPermissionSetsFromDB 批量读取同一用户在指定项目的业务授权。
// 调用方负责在同一事务内核验有效身份、项目启用状态和操作范围；返回值仍需与 Casbin 相交。
// 成员资格、继承/独立模式、项目例外及全局个人拒绝在这里使用唯一计算来源。
func ProjectPermissionSetsFromDB(tx *gorm.DB, userID string, projectIDs []string) (map[string]map[string]bool, error) {
	result := map[string]map[string]bool{}
	projectIDs = uniqueSorted(projectIDs)
	if userID == "" || len(projectIDs) == 0 {
		return result, nil
	}
	// 显式项目列表来自调用方已核验的目录；Table 避免当前单项目回调截断批量结果。
	var memberships []string
	if err := database.EffectiveProjectMembers(tx).Where("user_id = ? AND project_id IN ?", userID, projectIDs).Pluck("project_id", &memberships).Error; err != nil {
		return nil, err
	}
	if len(memberships) == 0 {
		return result, nil
	}
	var independentIDs []string
	if err := tx.Table("project_authorizations").Where("project_id IN ?", memberships).Pluck("project_id", &independentIDs).Error; err != nil {
		return nil, err
	}
	independent := map[string]bool{}
	for _, id := range independentIDs {
		independent[id] = true
	}
	inherited := []string{}
	for _, id := range memberships {
		result[id] = map[string]bool{}
		if !independent[id] {
			inherited = append(inherited, id)
		}
	}
	if len(inherited) > 0 {
		var codes []string
		if err := tx.Model(&model.RolePermission{}).Select("role_permissions.permission").Joins("JOIN user_roles ON user_roles.role_id = role_permissions.role_id").Where("user_roles.user_id = ?", userID).Pluck("role_permissions.permission", &codes).Error; err != nil {
			return nil, err
		}
		for _, id := range inherited {
			for _, code := range codes {
				if ProjectPermission(code) {
					result[id][code] = true
				}
			}
		}
	}
	if len(independentIDs) > 0 {
		var rules []struct{ ProjectID, Permission string }
		if err := tx.Model(&model.RolePermission{}).Select("project_member_roles.project_id, role_permissions.permission").Joins("JOIN project_member_roles ON project_member_roles.role_id = role_permissions.role_id").Where("project_member_roles.user_id = ? AND project_member_roles.project_id IN ?", userID, independentIDs).Scan(&rules).Error; err != nil {
			return nil, err
		}
		for _, rule := range rules {
			if ProjectPermission(rule.Permission) {
				result[rule.ProjectID][rule.Permission] = true
			}
		}
		var overrides []model.ProjectMemberPermission
		if err := tx.Table("project_member_permissions").Where("user_id = ? AND project_id IN ?", userID, independentIDs).Scan(&overrides).Error; err != nil {
			return nil, err
		}
		for _, item := range overrides {
			if item.Effect == model.PermissionAllow && ProjectPermission(item.Permission) {
				result[item.ProjectID][item.Permission] = true
			}
		}
		for _, item := range overrides {
			if item.Effect == model.PermissionDeny {
				delete(result[item.ProjectID], item.Permission)
			}
		}
	}
	var globalOverrides []model.UserPermission
	if err := tx.Where("user_id = ?", userID).Find(&globalOverrides).Error; err != nil {
		return nil, err
	}
	for _, item := range globalOverrides {
		if item.Effect == model.PermissionAllow && ProjectPermission(item.Permission) {
			for _, id := range inherited {
				result[id][item.Permission] = true
			}
		}
	}
	for _, item := range globalOverrides {
		if item.Effect == model.PermissionDeny {
			for _, set := range result {
				delete(set, item.Permission)
			}
		}
	}
	return result, nil
}
