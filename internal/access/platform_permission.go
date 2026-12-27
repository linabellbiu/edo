package access

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
)

// currentAccountPermission 只收紧已经被 Casbin 允许的账号权限，项目资源还要核对实时成员资格。
// 角色、个人允许/拒绝及当前身份在同一条参数化查询中判定，避免读取不同提交的组合。
func (s *Service) currentAccountPermission(ctx context.Context, user *model.User, permission, projectID string) (bool, error) {
	scope, _ := database.DepartmentScopeFromContext(ctx)
	if scope.UserID != "" && scope.UserID != user.ID {
		return false, nil
	}
	// 无项目上下文时继续核对部门范围；跨部门访问已授权项目时 scope.DepartmentID 属于项目，用户本体按 user.DepartmentID 复核。
	if scope.ProjectID == "" && scope.DepartmentID != "" && scope.DepartmentID != user.DepartmentID {
		return false, nil
	}
	identityCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, AllDepartments: true})
	query := func() *gorm.DB { return s.db.Session(&gorm.Session{NewDB: true}).WithContext(identityCtx) }
	var count int64
	account := query().Model(&model.User{}).
		Where("users.uuid = ? AND users.is_active = ? AND users.auth_version = ? AND users.department_id = ? AND users.is_superuser = ?", user.ID, true, user.AuthVersion, user.DepartmentID, false).
		Where(accountPermissionPredicate(permission))
	if projectID != "" {
		// 项目归属部门与成员所属部门可以不同。只在这个项目检查个人直授和直属部门分配。
		project := query().Table("projects").Select("1").
			Where("projects.uuid = ? AND projects.is_active = TRUE AND projects.is_default = FALSE", projectID).
			Where(`(EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = projects.uuid AND m.user_id = users.uuid)
				OR EXISTS (SELECT 1 FROM project_departments pd JOIN departments d ON d.uuid = pd.department_id AND d.is_active = TRUE
					WHERE pd.project_id = projects.uuid AND pd.department_id = users.department_id))`)
		if scope.DepartmentID != "" {
			project = project.Where("projects.department_id = ?", scope.DepartmentID)
		}
		account = account.Where("EXISTS (?)", project)
	}
	err := account.Count(&count).Error
	if err != nil {
		s.logger.ErrorContext(ctx, "复核账号权限失败", "operation", "account_permission_recheck", "project_id", projectID, "user_id", user.ID, "permission", permission, "err", err)
		return false, errors.New("权限校验暂时不可用，请稍后重试")
	}
	return count == 1, nil
}

// 单项核验直接按用户与直属部门查索引，同时用于识别项目成员管理员。
// 同一语句内检查两处禁止，再接受任意来源的允许。
func accountPermissionPredicate(code string) clause.Expr {
	return gorm.Expr(`(
		NOT EXISTS (SELECT 1 FROM user_permissions p WHERE p.user_id = users.uuid AND p.permission = ? AND p.effect = ?)
		AND NOT EXISTS (SELECT 1 FROM department_permissions p JOIN departments d ON d.uuid = p.department_id AND d.is_active = TRUE
			WHERE p.department_id = users.department_id AND p.permission = ? AND p.effect = ?)
		AND (EXISTS (SELECT 1 FROM user_permissions p WHERE p.user_id = users.uuid AND p.permission = ? AND p.effect = ?)
			OR EXISTS (SELECT 1 FROM user_roles ur JOIN role_permissions r ON r.role_id = ur.role_id
				WHERE ur.user_id = users.uuid AND r.permission = ?)
			OR EXISTS (SELECT 1 FROM departments d WHERE d.uuid = users.department_id AND d.is_active = TRUE AND (
				EXISTS (SELECT 1 FROM department_permissions p WHERE p.department_id = d.uuid AND p.permission = ? AND p.effect = ?)
				OR EXISTS (SELECT 1 FROM department_roles dr JOIN role_permissions r ON r.role_id = dr.role_id
					WHERE dr.department_id = d.uuid AND r.permission = ?))))
	)`, code, model.PermissionDeny, code, model.PermissionDeny, code, model.PermissionAllow, code, code, model.PermissionAllow, code)
}
