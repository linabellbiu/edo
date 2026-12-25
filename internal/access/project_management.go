package access

import (
	"context"
	"errors"
	"fmt"

	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
)

var (
	ErrProjectAuthorizationConflict    = errors.New("项目成员或授权已变化，请重新读取后确认")
	ErrProjectAuthorizationUnavailable = errors.New("项目授权暂时不可用，请稍后重试")
	ErrProjectAuthorizationSync        = errors.New("项目授权已保存，权限同步尚未完成，请刷新后查看")
)

var ErrProjectLastOwner = errors.New("请先指定另一名项目管理员，再移除或更改当前管理员")

// 只复核平台成员管理权限，调用方还须在同一事务限定可管理项目。
func (s *Service) projectMemberManager(tx *gorm.DB, actor *model.User) (*model.User, error) {
	if actor == nil {
		return nil, ErrAccessDelegationDenied
	}
	var current model.User
	if err := tx.First(&current, "uuid = ?", actor.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAccessDelegationDenied
		}
		return nil, err
	}
	if !current.IsActive || current.AuthVersion != actor.AuthVersion || current.IsSuperuser != actor.IsSuperuser || current.DepartmentID != actor.DepartmentID {
		return nil, ErrAccessDelegationDenied
	}
	if current.IsSuperuser {
		return &current, nil
	}
	permissions, err := platformPermissionSetFromDB(tx, current.ID)
	if err != nil {
		return nil, err
	}
	allowed, err := s.HasCasbinPermission(tx.Statement.Context, &current, "project.member.update")
	if err != nil {
		return nil, err
	}
	if !permissions["project.member.update"] || !allowed {
		return nil, ErrAccessDelegationDenied
	}
	return &current, nil
}

// 所有普通成员写入先锁默认项目，保持兜底成员资格与普通项目分配一致。
func lockDefaultProjectMembership(tx *gorm.DB) error {
	return database.LockDefaultProjectMembership(tx)
}

func lockProjectMembers(tx *gorm.DB, id string) (*model.Project, error) {
	if err := lockDefaultProjectMembership(tx); err != nil {
		return nil, err
	}
	// 与回滚任务相同，先取得写锁再读取授权。MySQL/PostgreSQL 锁定此项目行，
	// SQLite 提前取得写锁，避免两个读事务同时升级；不改变项目更新时间。
	if err := tx.Model(&model.Project{}).Where("uuid = ?", id).
		UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
		return nil, fmt.Errorf("锁定项目成员配置失败: %w", err)
	}
	var project model.Project
	if err := tx.First(&project, "uuid = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectNotFound
		}
		return nil, fmt.Errorf("读取已锁定项目失败: %w", err)
	}
	return &project, nil
}

// 个人和部门授权用同一套管理员条件，批量核对时不逐个读取用户角色。
// 项目成员管理是平台权限，普通账号的个人拒绝优先于角色和个人允许。
func activeMemberManagers(tx *gorm.DB) *gorm.DB {
	const code = "project.member.update"
	return tx.Table("users u").Select("u.uuid").Where("u.is_active = TRUE").Where(`u.is_superuser OR (
        NOT EXISTS (SELECT 1 FROM user_permissions v WHERE v.user_id = u.uuid AND v.permission = ? AND v.effect = ?)
        AND (EXISTS (SELECT 1 FROM user_permissions v WHERE v.user_id = u.uuid AND v.permission = ? AND v.effect = ?)
        OR EXISTS (SELECT 1 FROM user_roles ur JOIN role_permissions r ON r.role_id = ur.role_id WHERE ur.user_id = u.uuid AND r.permission = ?))
    )`, code, model.PermissionDeny, code, model.PermissionAllow, code)
}

func usableProjectManager(tx *gorm.DB, userID string) (bool, error) {
	var count int64
	err := activeMemberManagers(tx).Where("u.uuid = ?", userID).Count(&count).Error
	return count > 0, err
}

// 个人直授撤销后只检查实际退出的项目。其他部门继承和个人直授均可保留管理员。
func preserveProjectManagers(tx *gorm.DB, ids []string, targetID string) error {
	if len(ids) == 0 {
		return nil
	}
	manager, err := usableProjectManager(tx, targetID)
	if err != nil || !manager {
		return err
	}
	var retained int64
	if err := database.EffectiveProjectMembers(tx).
		Where("project_id IN ? AND user_id IN (?)", ids, activeMemberManagers(tx)).
		Distinct("project_id").Count(&retained).Error; err != nil {
		return fmt.Errorf("核对剩余项目管理员失败: %w", err)
	}
	if retained != int64(len(ids)) {
		return ErrProjectLastOwner
	}
	return nil
}

func (s *Service) authorizeProjectManagement(ctx context.Context, user *model.User, project *model.Project, permission string) (err error) {
	defer func() {
		if err != nil {
			s.logger.WarnContext(ctx, "项目管理权限复核失败", "operation", "project_management_authorize", "project_id", project.ID, "user_id", user.ID, "permission", permission, "err", err)
		}
	}()
	current, err := FreshPlatformPermissions(s.db, ctx, user.ID)
	if err != nil {
		return err
	}
	if project.IsDefault && !current.User.IsSuperuser {
		return ErrAccessDelegationDenied
	}
	if !current.User.IsSuperuser && project.DepartmentID != current.User.DepartmentID {
		var count int64
		if err := database.EffectiveProjectMembers(s.db.WithContext(allDepartmentsContext(ctx, user.ID))).
			Where("project_id = ? AND user_id = ?", project.ID, user.ID).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return ErrAccessDelegationDenied
		}
	}
	allowed, err := s.HasPermission(ctx, &current.User, permission)
	if err != nil {
		return err
	}
	if !allowed || !current.Permissions[permission] {
		return ErrAccessDelegationDenied
	}
	return nil
}
