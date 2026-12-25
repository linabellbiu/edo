package access

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

// CurrentUserPermissions 保留 Casbin 授权，并以当前事务表收紧身份响应中的权限。
// 跨实例策略尚未重载时不能重新展示已撤销的权限，也不能仅凭数据库记录扩大授权。
func (s *Service) CurrentUserPermissions(ctx context.Context, user *model.User) (permissions []string, err error) {
	permissions = []string{}
	if user == nil {
		return permissions, nil
	}
	scope, _ := database.DepartmentScopeFromContext(ctx)
	defer func() {
		if err != nil {
			logger := s.logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.WarnContext(ctx, "复核当前身份权限失败", "operation", "current_user_permissions", "user_id", user.ID, "project_id", scope.ProjectID, "err", err)
		}
	}()
	if scope.UserID != "" && scope.UserID != user.ID {
		return nil, ErrAccessDelegationDenied
	}
	// 嵌套事务的 SAVEPOINT 无法提高外层隔离级别；此入口必须从根数据库建立快照。
	if _, nested := s.db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return nil, errors.New("当前身份权限复核不能复用已有事务")
	}
	candidates, err := s.UserPermissions(ctx, user)
	if err != nil {
		return nil, err
	}
	// 明确采用一致只读快照，防止角色和个人拒绝分别读到不同提交后组合出旧授权。
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 跨部门访问已授权项目时 scope.DepartmentID 属于项目，用户本体需按跨部门身份上下文查询，再核对原部门未变。
		identityContext := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, AllDepartments: true})
		var current model.User
		if err := tx.WithContext(identityContext).First(&current, "uuid = ?", user.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccessDelegationDenied
			}
			return err
		}
		if !current.IsActive || current.AuthVersion != user.AuthVersion || current.DepartmentID != user.DepartmentID || current.IsSuperuser != user.IsSuperuser {
			return ErrAccessDelegationDenied
		}
		if scope.ProjectID != "" {
			if err := checkProjectScope(tx, scope, &current); err != nil {
				return err
			}
		}
		if current.IsSuperuser {
			permissions = []string{"*"}
			return nil
		}
		// 同一账号只读取一次角色与个人规则，未选择项目时不返回交付动作。
		account, err := accountPermissionSetFromDB(tx.WithContext(identityContext), user.ID)
		if err != nil {
			return err
		}
		for _, code := range candidates {
			if account[code] && (scope.ProjectID != "" || !ProjectPermission(code)) {
				permissions = append(permissions, code)
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return permissions, nil
}
