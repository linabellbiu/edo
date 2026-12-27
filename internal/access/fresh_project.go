package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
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
		if err := database.EffectiveUserRoles(tx).Where("user_id = ?", userID).Order("role_id ASC").Pluck("role_id", &result.Roles).Error; err != nil {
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

// 调用方已经在同一事务核对账号身份，此处只核对项目与成员范围。
func checkProjectScope(tx *gorm.DB, scope database.DepartmentScope, user *model.User) error {
	if scope.ProjectID == "" || scope.DepartmentID == "" {
		return ErrAccessDelegationDenied
	}
	var project model.Project
	projectQuery := tx
	if scope.ProjectID == database.GlobalDefaultProjectID() {
		// 默认项目的所属部门仅为历史信息，普通账号仍按自身部门隔离。
		projectQuery = tx.WithContext(database.WithDepartmentScope(tx.Statement.Context, database.DepartmentScope{UserID: user.ID, AllDepartments: true}))
	}
	if err := projectQuery.First(&project, "uuid = ?", scope.ProjectID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAccessDelegationDenied
		}
		return err
	}
	departmentID := project.DepartmentID
	if project.IsDefault && !user.IsSuperuser {
		if scope.AllDepartments {
			return ErrAccessDelegationDenied
		}
		departmentID = user.DepartmentID
	}
	if !project.IsActive || departmentID != scope.DepartmentID {
		return ErrAccessDelegationDenied
	}
	if user.IsSuperuser {
		return nil
	}
	var member model.ProjectMember
	err := database.EffectiveProjectMembers(tx).Where("project_id = ? AND user_id = ?", scope.ProjectID, user.ID).Take(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrAccessDelegationDenied
	}
	return err
}

// FreshProjectPermissions 实时核对身份、项目成员资格及账号操作权限。
func FreshProjectPermissions(db *gorm.DB, ctx context.Context, userID, projectID string) (*FreshProjectAuthorization, error) {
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
		if err := checkProjectScope(tx, scope, &result.User); err != nil {
			return err
		}
		if err := database.EffectiveUserRoles(tx).Where("user_id = ?", userID).Order("role_id ASC").Pluck("role_id", &result.Roles).Error; err != nil {
			return err
		}
		if result.User.IsSuperuser {
			for _, permission := range Catalog() {
				if ProjectPermission(permission.Code) {
					result.Permissions[permission.Code] = true
				}
			}
		} else {
			var err error
			result.Permissions, err = accountPermissionSetFromDB(tx, userID)
			if err != nil {
				return err
			}
			maps.DeleteFunc(result.Permissions, func(code string, _ bool) bool { return !ProjectPermission(code) })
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
