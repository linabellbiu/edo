package database

import (
	"edo/internal/model"
	"gorm.io/gorm"
)

// LockDefaultProjectMembership 让新用户、普通成员变更和默认授权保存共用锁顺序。
func LockDefaultProjectMembership(tx *gorm.DB) error {
	scope, _ := DepartmentScopeFromContext(tx.Statement.Context)
	ctx := WithDepartmentScope(tx.Statement.Context, DepartmentScope{UserID: scope.UserID, AllDepartments: true})
	return tx.WithContext(ctx).Model(&model.Project{}).Where("uuid = ?", GlobalDefaultProjectID()).
		UpdateColumn("updated_at", gorm.Expr("updated_at")).Error
}

// EffectiveProjectMembers 合并个人直授与当前启用部门的直属成员，每人每项目最多一行。
// 两个来源重叠时保留个人行的 ID 与加入时间，仅继承时不虚构个人记录。
// 无普通成员关系时才兜底到全局默认项目，项目停用不恢复默认资格。
func EffectiveProjectMembers(db *gorm.DB) *gorm.DB {
	members := db.Session(&gorm.Session{NewDB: true}).Raw(`
		SELECT m.id, m.project_id, m.user_id, m.created_at,
		       TRUE AS direct_access, (pd.id IS NOT NULL) AS department_access
		FROM project_members m JOIN projects p ON p.uuid = m.project_id
		LEFT JOIN users u ON u.uuid = m.user_id
		LEFT JOIN departments d ON d.uuid = u.department_id AND d.is_active = TRUE
		LEFT JOIN project_departments pd ON pd.department_id = d.uuid AND pd.project_id = m.project_id
		WHERE p.is_default = FALSE
		UNION ALL
		SELECT 0, pd.project_id, u.uuid, NULL, FALSE, TRUE
		FROM project_departments pd
		JOIN projects p ON p.uuid = pd.project_id AND p.is_default = FALSE
		JOIN departments d ON d.uuid = pd.department_id AND d.is_active = TRUE
		JOIN users u ON u.department_id = d.uuid
		WHERE NOT EXISTS (
			SELECT 1 FROM project_members m WHERE m.project_id = pd.project_id AND m.user_id = u.uuid
		)
		UNION ALL
		SELECT COALESCE(m.id, 0), p.uuid, u.uuid, m.created_at, FALSE, FALSE
		FROM users u CROSS JOIN projects p
		LEFT JOIN project_members m ON m.project_id = p.uuid AND m.user_id = u.uuid
		WHERE p.is_default = TRUE AND p.uuid = ?
		AND NOT EXISTS (
			SELECT 1 FROM project_members ordinary_member
			JOIN projects ordinary_project ON ordinary_project.uuid = ordinary_member.project_id
			WHERE ordinary_member.user_id = u.uuid AND ordinary_project.is_default = FALSE
		)
		AND NOT EXISTS (
			SELECT 1 FROM project_departments pd
			JOIN projects ordinary_project ON ordinary_project.uuid = pd.project_id AND ordinary_project.is_default = FALSE
			JOIN departments d ON d.uuid = pd.department_id AND d.is_active = TRUE
			WHERE pd.department_id = u.department_id
		)
	`, GlobalDefaultProjectID())
	return db.Table("(?) AS project_members", members)
}
