package access

import (
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

// ProjectPermissionSetsFromDB 批量读取同一用户在指定项目的业务授权。
// 调用方负责在同一事务内核验有效身份、项目启用状态和操作范围；返回值仍需与 Casbin 相交。
func ProjectPermissionSetsFromDB(tx *gorm.DB, userID string, projectIDs []string) (map[string]map[string]bool, error) {
	result := map[string]map[string]bool{}
	projectIDs = uniqueSorted(projectIDs)
	if userID == "" || len(projectIDs) == 0 {
		return result, nil
	}
	sets, err := memberProjectPermissions(tx, []string{userID}, projectIDs)
	if err != nil {
		return nil, err
	}
	for member, set := range sets {
		result[member.ProjectID] = set
	}
	return result, nil
}

type memberProject struct{ UserID, ProjectID string }

// memberProjectPermissions 在同一批查询中按用户和项目分别计算权限。仅管理账号时需要比较全部项目。
func memberProjectPermissions(tx *gorm.DB, userIDs, projectIDs []string) (map[memberProject]map[string]bool, error) {
	result := make(map[memberProject]map[string]bool)
	query := database.EffectiveProjectMembers(tx).Select("user_id", "project_id").Where("user_id IN ?", userIDs)
	if len(projectIDs) > 0 {
		query = query.Where("project_id IN ?", projectIDs)
	}
	var memberships []memberProject
	if err := query.Scan(&memberships).Error; err != nil {
		return nil, err
	}
	if len(memberships) == 0 {
		return result, nil
	}
	// 同一账号在各项目使用相同的动作权限。各项目返回独立集合，调用方可安全地再按资源收紧。
	byUser := map[string][]map[string]bool{}
	for _, member := range memberships {
		set := make(map[string]bool)
		result[member] = set
		byUser[member.UserID] = append(byUser[member.UserID], set)
	}
	var rules []struct{ UserID, Permission string }
	if err := tx.Model(&model.RolePermission{}).Select("user_roles.user_id, role_permissions.permission").
		Joins("JOIN (?) AS user_roles ON user_roles.role_id = role_permissions.role_id", database.EffectiveUserRoles(tx)).
		Where("user_roles.user_id IN ?", userIDs).Find(&rules).Error; err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if ProjectPermission(rule.Permission) {
			for _, set := range byUser[rule.UserID] {
				set[rule.Permission] = true
			}
		}
	}
	var globalOverrides []model.UserPermission
	if err := database.EffectiveUserPermissions(tx).Where("user_id IN ?", userIDs).Find(&globalOverrides).Error; err != nil {
		return nil, err
	}
	for _, item := range globalOverrides {
		if item.Effect == model.PermissionAllow && ProjectPermission(item.Permission) {
			for _, set := range byUser[item.UserID] {
				set[item.Permission] = true
			}
		}
	}
	for _, item := range globalOverrides {
		if item.Effect == model.PermissionDeny {
			for _, set := range byUser[item.UserID] {
				delete(set, item.Permission)
			}
		}
	}
	return result, nil
}
