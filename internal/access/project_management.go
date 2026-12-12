package access

import (
	"context"
	"errors"
	"fmt"

	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
)

var ErrProjectLastOwner = errors.New("请先指定另一名项目管理员，再移除或更改当前管理员")

// 所有普通成员写入先锁默认项目，和默认独立授权保存共用边界。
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

// 移除项目访问前确认项目里仍有人能继续分配成员，避免出现无人可管理的项目。
// 只有实际具备 project.member.update 的有效成员才算负责人，角色本身不再绑定项目。
func preserveProjectManager(tx *gorm.DB, project *model.Project, targetID string) error {
	manager, err := usableProjectManager(tx, targetID, project.ID)
	if err != nil {
		return err
	}
	if !manager {
		return nil
	}
	var remaining []string
	if err := tx.Model(&model.ProjectMember{}).
		Where("project_id = ? AND user_id <> ?", project.ID, targetID).
		Pluck("user_id", &remaining).Error; err != nil {
		return fmt.Errorf("核对剩余项目管理员失败: %w", err)
	}
	for _, memberID := range remaining {
		manager, err := usableProjectManager(tx, memberID, project.ID)
		if err != nil {
			return err
		}
		if manager {
			return nil
		}
	}
	return ErrProjectLastOwner
}

// usableProjectManager 判断成员当前是否还能继续管理项目：账号有效且具备项目成员管理权限，不限所属部门。
func usableProjectManager(tx *gorm.DB, userID, projectID string) (bool, error) {
	allDeptTx := tx.WithContext(allDepartmentsContext(tx.Statement.Context, userID))
	var user model.User
	if err := allDeptTx.First(&user, "uuid = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if !user.IsActive {
		return false, nil
	}
	if user.IsSuperuser {
		return true, nil
	}
	var project model.Project
	if err := allDeptTx.First(&project, "uuid = ?", projectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	permissions, err := platformPermissionSetFromDB(allDeptTx, userID)
	if err != nil {
		return false, err
	}
	return permissions["project.member.update"], nil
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
		if err := s.db.WithContext(allDepartmentsContext(ctx, user.ID)).Model(&model.ProjectMember{}).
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
