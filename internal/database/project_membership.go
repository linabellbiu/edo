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

// EffectiveProjectMembers 是只读成员集合。默认项目按普通项目的持久成员关系兜底，
// 不因项目停用恢复资格，也不把历史默认成员行当作访问授权。
// 虚拟成员没有加入时间；已有且仍符合资格的默认行保留原内部 ID 与时间。
func EffectiveProjectMembers(db *gorm.DB) *gorm.DB {
	members := db.Session(&gorm.Session{NewDB: true}).Raw(`
		SELECT m.id, m.project_id, m.user_id, m.created_at
		FROM project_members m JOIN projects p ON p.uuid = m.project_id
		WHERE p.is_default = ?
		UNION ALL
		SELECT COALESCE(m.id, 0) AS id, p.uuid AS project_id, u.uuid AS user_id, m.created_at
		FROM users u CROSS JOIN projects p
		LEFT JOIN project_members m ON m.project_id = p.uuid AND m.user_id = u.uuid
		WHERE p.is_default = ? AND p.uuid = ?
		AND NOT EXISTS (
			SELECT 1 FROM project_members ordinary_member
			JOIN projects ordinary_project ON ordinary_project.uuid = ordinary_member.project_id
			WHERE ordinary_member.user_id = u.uuid AND ordinary_project.is_default = ?
		)
	`, false, true, GlobalDefaultProjectID(), false)
	return db.Table("(?) AS project_members", members)
}
