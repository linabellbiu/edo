package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"edo/internal/model"
)

var (
	ErrSelfAccessUpdate       = errors.New("不能修改自己的角色或权限")
	ErrAccessDelegationDenied = errors.New("不能授予超出当前账户有效权限的角色或权限")
	ErrUserAccessSyncDisabled = errors.New("访问配置已保存，但权限策略同步失败；为防止旧权限继续生效，目标账户已停用")
	ErrUserAccessSyncUnsafe   = errors.New("访问配置已保存，但权限策略同步和账户安全停用均失败")
	ErrUserCreatedSyncPending = errors.New("用户已创建，但权限策略同步尚未完成")
)

// validatedRolePermissionSet 校验角色存在性并返回角色携带的全部权限。
// 分配角色时逐项检查权限，不能用用户拒绝项抵消越权授权。
func validatedRolePermissionSet(tx *gorm.DB, roleIDs []string) (map[string]struct{}, error) {
	result := make(map[string]struct{})
	if len(roleIDs) == 0 {
		return result, nil
	}
	var roleCount int64
	if err := tx.Model(&model.Role{}).Where("uuid IN ?", roleIDs).Count(&roleCount).Error; err != nil {
		return nil, fmt.Errorf("查询待分配角色失败: %w", err)
	}
	if roleCount != int64(len(roleIDs)) {
		return nil, ErrInvalidUserRoles
	}
	var permissions []string
	if err := tx.Model(&model.RolePermission{}).Where("role_id IN ?", roleIDs).
		Pluck("permission", &permissions).Error; err != nil {
		return nil, fmt.Errorf("查询待分配角色权限失败: %w", err)
	}
	for _, permission := range permissions {
		for _, code := range []string{permission} {
			result[code] = struct{}{}
		}
	}
	return result, nil
}

// 仅将继承项加入委派校验，写入时仍只使用调用方提交的个人配置。
func validateMemberAccess(tx *gorm.DB, actor, target *model.User, roleIDs, allow []string) error {
	inherited, err := readDepartmentAccess(tx, target.DepartmentID)
	if err != nil {
		return fmt.Errorf("读取成员部门授权失败: %w", err)
	}
	return validateMemberGrants(tx, actor, PermissionUserUpdate, target.ID, roleIDs, allow, inherited)
}

func validateMemberGrants(tx *gorm.DB, actor *model.User, action, targetID string, roleIDs, allow []string, inherited *DepartmentAccess) error {
	permissions, err := validatedRolePermissionSet(tx, uniqueSorted(slices.Concat(roleIDs, inherited.RoleIDs)))
	if err != nil {
		return err
	}
	return validateAccessDelegation(tx, actor, action, targetID, permissions, slices.Concat(allow, inherited.PermissionOverrides.Allow))
}

// validateAccessDelegation 从数据库读取当前权限，防止 Casbin 缓存尚未同步时越权授权。
func validateAccessDelegation(
	tx *gorm.DB,
	actor *model.User,
	requiredPermission string,
	targetUserID string,
	rolePermissions map[string]struct{},
	directAllow []string,
) error {
	if actor == nil {
		// nil 仅供包内受信任的初始化和测试路径使用；HTTP 接口必须始终传入当前操作者。
		return nil
	}
	var storedActor model.User
	if err := tx.First(&storedActor, "uuid = ?", actor.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAccessDelegationDenied
		}
		return fmt.Errorf("查询权限配置操作者失败: %w", err)
	}
	if !storedActor.IsActive {
		return ErrAccessDelegationDenied
	}
	if storedActor.IsSuperuser {
		return nil
	}
	if targetUserID != "" && storedActor.ID == targetUserID {
		return ErrSelfAccessUpdate
	}
	effective, err := platformPermissionSetFromDB(tx, storedActor.ID)
	if err != nil {
		return err
	}
	if _, ok := effective[requiredPermission]; !ok {
		return ErrAccessDelegationDenied
	}
	// 角色和个人例外都是全局的：项目内权限不在这里判定。用户在某项目是否真正使用
	// 这些权限，取决于项目成员资格（由该项目的成员管理员授予），因此只校验平台权限子集。
	for permission := range rolePermissions {
		if ProjectPermission(permission) {
			continue
		}
		if _, ok := effective[permission]; !ok {
			return ErrAccessDelegationDenied
		}
	}
	for _, permission := range directAllow {
		if ProjectPermission(permission) {
			continue
		}
		if _, ok := effective[permission]; !ok {
			return ErrAccessDelegationDenied
		}
	}
	return nil
}

// syncUserAccessOrDisable 处理数据库提交后的策略同步失败。
// 同步失败可能遗留已撤销的权限，因此停用账户并递增认证版本，使各实例拒绝旧会话。
func (s *Service) syncUserAccessOrDisable(ctx context.Context, userID, operation string) error {
	if err := s.syncPolicyAffecting(operation, []string{userID}); err == nil {
		return nil
	} else {
		safeContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		result := s.db.WithContext(safeContext).Model(&model.User{}).Where("uuid = ?", userID).Updates(map[string]any{
			"is_active": false, "auth_version": gorm.Expr("auth_version + ?", 1), "updated_at": time.Now().UTC(),
		})
		if result.Error != nil || result.RowsAffected != 1 {
			s.logger.Error("权限策略同步失败且无法安全停用目标账户", "operation", operation, "user_id", userID, "sync_err", err, "disable_err", result.Error, "rows_affected", result.RowsAffected)
			return fmt.Errorf("%w: %v", ErrUserAccessSyncUnsafe, err)
		}
		s.logger.Error("权限策略同步失败，目标账户已安全停用", "operation", operation, "user_id", userID, "err", err)
		s.invalidations.Load().UserChanged(safeContext, userID)
		return ErrUserAccessSyncDisabled
	}
}
