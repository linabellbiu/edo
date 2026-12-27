package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/account"
	"edo/internal/audit"
	"edo/internal/auth"
	"edo/internal/database"
	"edo/internal/model"
)

var ErrUserPasswordDenied = errors.New("不能修改该用户的密码")

// passwordResetTargets 供列表和写事务共用。第三方登录创建的账号不能在这里开通本地口令。
func passwordResetTargets(tx *gorm.DB, actor *model.User, ids []string) ([]string, error) {
	query := tx.Model(&model.User{}).Where("users.uuid IN ? AND users.uuid <> ? AND users.is_superuser = ?", ids, actor.ID, false).
		Where("NOT EXISTS (SELECT 1 FROM external_identities e WHERE e.user_id = users.uuid)")
	if !actor.IsSuperuser {
		// 管理用户密码属于平台操作，不能从当前业务项目取得额外权限。
		ctx := database.WithDepartmentScope(tx.Statement.Context, database.DepartmentScope{UserID: actor.ID, DepartmentID: actor.DepartmentID})
		permissions, err := platformPermissionSetFromDB(tx.WithContext(ctx), actor.ID)
		if err != nil {
			return nil, err
		}
		if _, ok := permissions[PermissionUserPasswordReset]; !ok {
			return nil, nil
		}
		query = query.Where("users.department_id = ?", actor.DepartmentID)
		// 与角色委派的上限一致，不能通过改密取得自己没有的平台权限。
		var unavailable []string
		for _, item := range catalog {
			if _, ok := permissions[item.Code]; !ok && !ProjectPermission(item.Code) {
				unavailable = append(unavailable, item.Code)
			}
		}
		if len(unavailable) > 0 {
			query = query.Where(`NOT EXISTS (SELECT 1 FROM (?) ur JOIN role_permissions rp ON rp.role_id = ur.role_id
				WHERE ur.user_id = users.uuid AND rp.permission IN ?)`, database.EffectiveUserRoles(tx), unavailable).
				Where(`NOT EXISTS (SELECT 1 FROM (?) up
					WHERE up.user_id = users.uuid AND up.effect = ? AND up.permission IN ?)`, database.EffectiveUserPermissions(tx), model.PermissionAllow, unavailable)
		}
	}
	var targets []string
	if err := query.Pluck("users.uuid", &targets).Error; err != nil {
		return nil, fmt.Errorf("查询可修改密码的用户失败: %w", err)
	}
	if actor.IsSuperuser || len(targets) == 0 {
		return targets, nil
	}
	// 改密后能够以目标身份登录，目标涉及的每个项目及其权限都必须在操作者范围内。
	sets, err := memberProjectPermissions(tx, append(targets, actor.ID), nil)
	if err != nil {
		return nil, fmt.Errorf("核对改密用户的项目范围失败: %w", err)
	}
	blocked := make(map[string]bool)
	for member, grants := range sets {
		mine := sets[memberProject{actor.ID, member.ProjectID}]
		if mine == nil {
			blocked[member.UserID] = true
			continue
		}
		for code := range grants {
			if !mine[code] {
				blocked[member.UserID] = true
				break
			}
		}
	}
	eligible := targets[:0]
	for _, id := range targets {
		if !blocked[id] {
			eligible = append(eligible, id)
		}
	}
	return eligible, nil
}

// ResetUserPassword 只更新目标的密码和认证版本，不变更账号状态、角色或项目关系。
func (s *Service) ResetUserPassword(ctx context.Context, actor *model.User, id, password string, record audit.RecordInput) error {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || actor == nil || actor.ID == "" || actor.ID != scope.UserID || id == "" || actor.ID == id {
		return ErrUserPasswordDenied
	}
	allowed, err := s.HasCasbinPermission(ctx, actor, PermissionUserPasswordReset)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrUserPasswordDenied
	}
	if err := account.ValidatePassword(password); err != nil {
		return err
	}
	// 在持有行锁前生成摘要。锁定后重新校验当前身份、授权和目标账号。
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var users []model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("uuid", "department_id", "is_active", "is_superuser", "auth_version").
			Where("uuid IN ?", []string{actor.ID, id}).Order("uuid").Find(&users).Error; err != nil {
			return fmt.Errorf("核对改密账号失败: %w", err)
		}
		if len(users) != 2 {
			return ErrUserPasswordDenied
		}
		current, target := users[0], users[1]
		if current.ID != actor.ID {
			current, target = target, current
		}
		if !current.IsActive || current.AuthVersion != actor.AuthVersion || current.IsSuperuser != actor.IsSuperuser ||
			current.DepartmentID != actor.DepartmentID || target.ID != id || target.IsSuperuser {
			return ErrUserPasswordDenied
		}
		targets, err := passwordResetTargets(tx, &current, []string{id})
		if err != nil {
			return err
		}
		if len(targets) != 1 {
			return ErrUserPasswordDenied
		}
		result := tx.Model(&model.User{}).Where("uuid = ? AND auth_version = ? AND is_superuser = ?", id, target.AuthVersion, false).
			Updates(map[string]any{"password_hash": hash, "auth_version": gorm.Expr("auth_version + 1"), "updated_at": time.Now().UTC()})
		if result.Error != nil {
			return fmt.Errorf("保存用户新密码失败: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrUserPasswordDenied
		}
		record.ActorUserID, record.Action = current.ID, PermissionUserPasswordReset
		record.ResourceType, record.ResourceID, record.Result = "user", id, model.AuditSucceeded
		record.Metadata = map[string]any{"operation": "user_password_reset"}
		return audit.NewService(tx).Record(ctx, record)
	}, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	s.invalidations.Load().UserChanged(context.WithoutCancel(ctx), id)
	return nil
}
