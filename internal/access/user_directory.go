package access

import (
	"context"
	"fmt"

	"edo/internal/database"
	"edo/internal/model"
)

type UserDirectoryEntry struct {
	RoleIDs             []string
	InheritedRoleIDs    []string
	InheritedOverrides  UserPermissionOverrides
	ProjectIDs          []string
	InheritedProjectIDs []string
	Overrides           UserPermissionOverrides
	CanResetPassword    bool
}

// UserDirectoryAccess 仅补充已经由部门范围过滤的一页用户，不按行查询角色、项目或改密资格。
func (s *Service) UserDirectoryAccess(ctx context.Context, actor *model.User, users []model.User) (map[string]*UserDirectoryEntry, error) {
	entries := make(map[string]*UserDirectoryEntry, len(users))
	ids := make([]string, 0, len(users))
	for i := range users {
		id := users[i].ID
		if entries[id] == nil {
			entries[id] = &UserDirectoryEntry{RoleIDs: []string{}, InheritedRoleIDs: []string{}, ProjectIDs: []string{}, InheritedProjectIDs: []string{}}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return entries, nil
	}
	db := s.db.WithContext(ctx)
	var roles []struct {
		UserID, RoleID string
		Inherited      bool
	}
	if err := database.UserRoleSources(db).Where("user_id IN ?", ids).Order("role_id").Scan(&roles).Error; err != nil {
		return nil, fmt.Errorf("查询用户角色失败: %w", err)
	}
	for _, row := range roles {
		entry := entries[row.UserID]
		if row.Inherited {
			entry.InheritedRoleIDs = append(entry.InheritedRoleIDs, row.RoleID)
		} else {
			entry.RoleIDs = append(entry.RoleIDs, row.RoleID)
		}
	}
	var members []struct {
		UserID, ProjectID              string
		DirectAccess, DepartmentAccess bool
	}
	// 只读本页已核准的用户。回填表单时不能将部门继承固化为个人直授。
	if err := database.EffectiveProjectMembers(db).Select("user_id, project_id, direct_access, department_access").
		Where("user_id IN ? AND (direct_access OR department_access)", ids).
		Order("project_id").Scan(&members).Error; err != nil {
		return nil, fmt.Errorf("查询用户项目访问失败: %w", err)
	}
	for _, row := range members {
		entry := entries[row.UserID]
		if row.DirectAccess {
			entry.ProjectIDs = append(entry.ProjectIDs, row.ProjectID)
		}
		if row.DepartmentAccess {
			entry.InheritedProjectIDs = append(entry.InheritedProjectIDs, row.ProjectID)
		}
	}
	var overrides []struct {
		model.UserPermission
		Inherited bool
	}
	if err := database.UserPermissionSources(db).Where("user_id IN ?", ids).Scan(&overrides).Error; err != nil {
		return nil, fmt.Errorf("查询用户权限覆盖失败: %w", err)
	}
	byUser := make(map[string][]model.UserPermission)
	inherited := make(map[string][]model.UserPermission)
	for _, item := range overrides {
		source := byUser
		if item.Inherited {
			source = inherited
		}
		source[item.UserID] = append(source[item.UserID], item.UserPermission)
	}
	for id, entry := range entries {
		entry.Overrides = userPermissionOverrides(byUser[id])
		entry.InheritedOverrides = userPermissionOverrides(inherited[id])
	}
	allowed, err := s.HasPermission(ctx, actor, PermissionUserPasswordReset)
	if err != nil {
		return nil, err
	}
	if allowed {
		targets, err := passwordResetTargets(db, actor, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range targets {
			entries[id].CanResetPassword = true
		}
	}
	return entries, nil
}
