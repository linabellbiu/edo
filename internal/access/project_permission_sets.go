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
	return projectPermissionSets(tx, userID, projectIDs, nil)
}

// 诊断只跟踪单个项目的一个权限，业务授权与诊断共用计算过程。
func projectPermissionSets(tx *gorm.DB, userID string, projectIDs []string, trace *PermissionDiagnosis) (map[string]map[string]bool, error) {
	result := map[string]map[string]bool{}
	projectIDs = uniqueSorted(projectIDs)
	if userID == "" || len(projectIDs) == 0 {
		return result, nil
	}
	sets, err := memberProjectPermissions(tx, []string{userID}, projectIDs, trace)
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
func memberProjectPermissions(tx *gorm.DB, userIDs, projectIDs []string, trace *PermissionDiagnosis) (map[memberProject]map[string]bool, error) {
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
	projects := make([]string, 0, len(memberships))
	for _, member := range memberships {
		result[member] = map[string]bool{}
		projects = append(projects, member.ProjectID)
	}
	var independentIDs []string
	if err := tx.Table("project_authorizations").Where("project_id IN ?", uniqueSorted(projects)).Pluck("project_id", &independentIDs).Error; err != nil {
		return nil, err
	}
	independent := map[string]bool{}
	for _, id := range independentIDs {
		independent[id] = true
	}
	inherited := map[string][]map[string]bool{}
	for member, set := range result {
		if !independent[member.ProjectID] {
			inherited[member.UserID] = append(inherited[member.UserID], set)
		}
	}
	fields := "role_permissions.permission"
	if trace != nil {
		fields += ", role_permissions.role_id"
	}
	if len(inherited) > 0 {
		var rules []struct{ UserID, RoleID, Permission string }
		if err := tx.Model(&model.RolePermission{}).Select("user_roles.user_id, "+fields).Joins("JOIN user_roles ON user_roles.role_id = role_permissions.role_id").Where("user_roles.user_id IN ?", userIDs).Find(&rules).Error; err != nil {
			return nil, err
		}
		for _, rule := range rules {
			if trace != nil && rule.Permission == trace.Permission {
				trace.RoleIDs = append(trace.RoleIDs, rule.RoleID)
			}
			if ProjectPermission(rule.Permission) {
				for _, set := range inherited[rule.UserID] {
					set[rule.Permission] = true
				}
			}
		}
	}
	if len(independentIDs) > 0 {
		if trace != nil {
			trace.Mode = "independent"
		}
		var rules []struct{ UserID, ProjectID, RoleID, Permission string }
		if err := tx.Model(&model.RolePermission{}).Select("project_member_roles.user_id, project_member_roles.project_id, "+fields).Joins("JOIN project_member_roles ON project_member_roles.role_id = role_permissions.role_id").Where("project_member_roles.user_id IN ? AND project_member_roles.project_id IN ?", userIDs, independentIDs).Find(&rules).Error; err != nil {
			return nil, err
		}
		for _, rule := range rules {
			if trace != nil && rule.Permission == trace.Permission {
				trace.RoleIDs = append(trace.RoleIDs, rule.RoleID)
			}
			if set := result[memberProject{rule.UserID, rule.ProjectID}]; set != nil && ProjectPermission(rule.Permission) {
				set[rule.Permission] = true
			}
		}
		var overrides []model.ProjectMemberPermission
		if err := tx.Table("project_member_permissions").Where("user_id IN ? AND project_id IN ?", userIDs, independentIDs).Scan(&overrides).Error; err != nil {
			return nil, err
		}
		for _, item := range overrides {
			if trace != nil && item.Permission == trace.Permission {
				trace.ProjectEffect = string(item.Effect)
			}
			set := result[memberProject{item.UserID, item.ProjectID}]
			if set != nil && item.Effect == model.PermissionAllow && ProjectPermission(item.Permission) {
				set[item.Permission] = true
			}
		}
		for _, item := range overrides {
			if item.Effect == model.PermissionDeny {
				delete(result[memberProject{item.UserID, item.ProjectID}], item.Permission)
			}
		}
	}
	var globalOverrides []model.UserPermission
	if err := tx.Where("user_id IN ?", userIDs).Find(&globalOverrides).Error; err != nil {
		return nil, err
	}
	for _, item := range globalOverrides {
		if trace != nil && item.Permission == trace.Permission {
			trace.GlobalEffect = string(item.Effect)
		}
		if item.Effect == model.PermissionAllow && ProjectPermission(item.Permission) {
			for _, set := range inherited[item.UserID] {
				set[item.Permission] = true
			}
		}
	}
	denied := map[string][]string{}
	for _, item := range globalOverrides {
		if item.Effect == model.PermissionDeny {
			denied[item.UserID] = append(denied[item.UserID], item.Permission)
		}
	}
	for member, set := range result {
		for _, code := range denied[member.UserID] {
			delete(set, code)
		}
	}
	return result, nil
}
