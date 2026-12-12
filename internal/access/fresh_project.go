package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

type FreshProjectAuthorization struct {
	User        model.User
	Roles       []string
	Permissions map[string]bool
	Digest      string
}

// HasCurrentProjectPermission 在已通过策略校验后复核当前项目成员、角色与个人拒绝。
func (s *Service) HasCurrentProjectPermission(ctx context.Context, user *model.User, permission string) (bool, error) {
	if user == nil || !ProjectPermission(permission) {
		return false, nil
	}
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" {
		return false, nil
	}
	authorization, err := FreshProjectPermissions(s.db, ctx, user.ID, scope.ProjectID)
	if errors.Is(err, ErrAccessDelegationDenied) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return authorization.Permissions[permission], nil
}

// FreshProjectPermissions reuses the same current-DB permission calculation as
// project delegation. It does not depend on an asynchronously reloaded enforcer.
func FreshProjectPermissions(db *gorm.DB, ctx context.Context, userID, projectID string) (*FreshProjectAuthorization, error) {
	return freshProjectPermissions(db, ctx, userID, projectID, false)
}

// FreshPlatformPermissions 实时从事务表复核操作者的有效身份、角色与全部平台权限（含基础设施与项目管理权限），
// 不依赖项目空间成员资格或异步重载的 Casbin 缓存。
func FreshPlatformPermissions(db *gorm.DB, ctx context.Context, userID string) (*FreshProjectAuthorization, error) {
	if userID == "" {
		return nil, ErrAccessDelegationDenied
	}
	result := &FreshProjectAuthorization{Permissions: map[string]bool{}}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		identityContext := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: userID, AllDepartments: true})
		if err := tx.WithContext(identityContext).First(&result.User, "uuid = ?", userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccessDelegationDenied
			}
			return err
		}
		if !result.User.IsActive {
			return ErrAccessDelegationDenied
		}
		if err := tx.Model(&model.UserRole{}).Where("user_id = ?", userID).Order("role_id ASC").Pluck("role_id", &result.Roles).Error; err != nil {
			return err
		}
		if result.User.IsSuperuser {
			for _, permission := range Catalog() {
				result.Permissions[permission.Code] = true
			}
			return nil
		}
		platformSet, err := platformPermissionSetFromDB(tx, userID)
		if err != nil {
			return err
		}
		for code := range platformSet {
			result.Permissions[code] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(result.Permissions))
	for code, allowed := range result.Permissions {
		if allowed {
			codes = append(codes, code)
		}
	}
	sort.Strings(codes)
	encoded, _ := json.Marshal([]any{"platform", result.User.ID, result.User.AuthVersion, result.User.IsSuperuser, result.Roles, codes})
	digest := sha256.Sum256(encoded)
	result.Digest = hex.EncodeToString(digest[:])
	return result, nil
}

// 只有项目自身的管理操作允许复核停用项目，业务操作仍必须拒绝停用项目。
func freshProjectPermissions(db *gorm.DB, ctx context.Context, userID, projectID string, allowInactive bool) (*FreshProjectAuthorization, error) {
	scope, ok := database.DepartmentScopeFromContext(ctx)
	if !ok || scope.ProjectID == "" || scope.ProjectID != projectID || scope.DepartmentID == "" || userID == "" {
		return nil, ErrAccessDelegationDenied
	}
	result := &FreshProjectAuthorization{Permissions: map[string]bool{}}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 只跨部门读取操作者身份；项目和授权查询继续使用冻结范围，普通成员随后核对部门。
		identityContext := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: userID, AllDepartments: true})
		if err := tx.WithContext(identityContext).First(&result.User, "uuid = ?", userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccessDelegationDenied
			}
			return err
		}
		if !result.User.IsActive {
			return ErrAccessDelegationDenied
		}
		var project model.Project
		projectQuery := tx
		if projectID == database.GlobalDefaultProjectID() {
			// 唯一默认项目的部门仅为历史元数据，不代表业务数据范围。
			projectQuery = tx.WithContext(identityContext)
		}
		if err := projectQuery.First(&project, "uuid = ?", projectID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccessDelegationDenied
			}
			return err
		}
		departmentID := project.DepartmentID
		if project.IsDefault && !result.User.IsSuperuser {
			departmentID = result.User.DepartmentID
			if scope.AllDepartments {
				return ErrAccessDelegationDenied
			}
		}
		if (!project.IsActive && !allowInactive) || departmentID != scope.DepartmentID {
			return ErrAccessDelegationDenied
		}
		var member model.ProjectMember
		err := database.EffectiveProjectMembers(tx).Where("project_id = ? AND user_id = ?", projectID, userID).Take(&member).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if !result.User.IsSuperuser && err != nil {
			return ErrAccessDelegationDenied
		}
		if err == nil {
			var roleErr error
			result.Roles, roleErr = projectRoleIDs(tx, userID, projectID)
			if roleErr != nil {
				return roleErr
			}
		}
		if result.User.IsSuperuser {
			for _, permission := range Catalog() {
				if ProjectPermission(permission.Code) {
					result.Permissions[permission.Code] = true
				}
			}
		} else {
			var err error
			result.Permissions, err = projectPermissionSetFromDB(tx, userID, projectID)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(result.Permissions))
	for code, allowed := range result.Permissions {
		if allowed {
			codes = append(codes, code)
		}
	}
	sort.Strings(codes)
	encoded, _ := json.Marshal([]any{projectID, result.User.ID, result.User.AuthVersion, result.User.IsSuperuser, result.Roles, codes})
	digest := sha256.Sum256(encoded)
	result.Digest = hex.EncodeToString(digest[:])
	return result, nil
}
