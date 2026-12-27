package access

import (
	"fmt"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

// ValidateRoleDelegation 供其他业务在同一事务中复用授权委派校验，不接受缺失或已停用的操作者。
func ValidateRoleDelegation(tx *gorm.DB, actor *model.User, requiredPermission string, roleIDs []string) error {
	if actor == nil {
		return ErrAccessDelegationDenied
	}
	permissions, err := validatedRolePermissionSet(tx, roleIDs)
	if err != nil {
		return err
	}
	return validateAccessDelegation(tx, actor, requiredPermission, "", permissions, nil)
}

// ValidateProvisioningDelegation 自动开户的成员会进入默认部门，启用登录方式时一并校验其继承的授权。
func ValidateProvisioningDelegation(tx *gorm.DB, actor *model.User, action string, roleIDs []string, autoCreate bool) error {
	if !autoCreate {
		return ValidateRoleDelegation(tx, actor, action, roleIDs)
	}
	if actor == nil {
		return ErrAccessDelegationDenied
	}
	scope := database.WithDepartmentScope(tx.Statement.Context, database.DepartmentScope{UserID: actor.ID, AllDepartments: true})
	inherited, err := readDepartmentAccess(tx.WithContext(scope), database.DefaultDepartmentID)
	if err != nil {
		return fmt.Errorf("核对自动开户部门权限失败: %w", err)
	}
	return validateMemberGrants(tx, actor, action, "", roleIDs, nil, inherited)
}
