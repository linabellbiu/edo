package database

import "gorm.io/gorm"

// 只按用户当前的直属部门展开。项目所属部门、父部门均不参与账号授权。
// 调用方在外层限制已核准的用户范围，不能根据当前项目推断成员所属部门。
const activeDepartmentMembers = `
 FROM users u JOIN departments d ON d.uuid = u.department_id AND d.is_active = TRUE
`

const inheritedRoles = activeDepartmentMembers + `
 JOIN department_roles dr ON dr.department_id = d.uuid WHERE u.is_superuser = FALSE`

const inheritedPermissions = activeDepartmentMembers + `
 JOIN department_permissions dp ON dp.department_id = d.uuid WHERE u.is_superuser = FALSE`

// EffectiveUserRoles 合并两种来源，同一成员的同一角色只计算一次。
func EffectiveUserRoles(db *gorm.DB) *gorm.DB {
	return db.Table(`(SELECT user_id, role_id FROM user_roles
		UNION SELECT u.uuid, dr.role_id` + inheritedRoles + `) AS user_roles`)
}

// EffectiveUserPermissions 对同一权限保留相反的决定，调用方始终以拒绝为准。
func EffectiveUserPermissions(db *gorm.DB) *gorm.DB {
	return db.Table(`(SELECT user_id, permission, effect FROM user_permissions
		UNION SELECT u.uuid, dp.permission, dp.effect` + inheritedPermissions + `) AS user_permissions`)
}

// UserRoleSources 与 UserPermissionSources 供成员编辑回显，不合并重复的个人直授和继承。
func UserRoleSources(db *gorm.DB) *gorm.DB {
	return db.Table(`(SELECT user_id, role_id, FALSE AS inherited FROM user_roles
		UNION ALL SELECT u.uuid, dr.role_id, TRUE` + inheritedRoles + `) AS role_sources`)
}

func UserPermissionSources(db *gorm.DB) *gorm.DB {
	return db.Table(`(SELECT user_id, permission, effect, FALSE AS inherited FROM user_permissions
		UNION ALL SELECT u.uuid, dp.permission, dp.effect, TRUE` + inheritedPermissions + `) AS permission_sources`)
}
