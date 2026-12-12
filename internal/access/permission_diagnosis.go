package access

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"edo/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PermissionDiagnosis 仅描述项目动作，不能代替业务资源范围及执行时鉴权。
type PermissionDiagnosis struct {
	Permission    string   `json:"permission"`
	Mode          string   `json:"mode"`
	RoleIDs       []string `json:"role_ids"`
	ProjectEffect string   `json:"project_effect,omitempty"`
	GlobalEffect  string   `json:"global_effect,omitempty"`
	Allowed       bool     `json:"allowed"`
	Reason        string   `json:"reason"`
}

func (s *Service) DiagnoseProjectPermission(ctx context.Context, actor *model.User, projectID, userID, permission string) (result *PermissionDiagnosis, err error) {
	defer func() { err = s.projectAuthorizationError(ctx, actor, projectID, "project_permission_diagnosis", err) }()
	if actor == nil {
		return nil, ErrAccessDelegationDenied
	}
	if uuid.Validate(userID) != nil || uuid.Validate(projectID) != nil || !IsKnown(permission) || !ProjectPermission(permission) {
		return nil, ErrProjectAuthorizationInvalid
	}
	result = &PermissionDiagnosis{Permission: permission, RoleIDs: []string{}, Mode: "inherited"}
	err = s.db.WithContext(allDepartmentsContext(ctx, actor.ID)).Transaction(func(tx *gorm.DB) error {
		var project model.Project
		if err := tx.First(&project, "uuid = ?", projectID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrProjectNotFound
			}
			return err
		}
		if _, err := s.authorizeProjectAuthorization(tx, actor, &project); err != nil {
			return err
		}
		sets, err := projectPermissionSets(tx, userID, []string{projectID}, result)
		if err != nil {
			return err
		}
		set, member := sets[projectID]
		if !member {
			// 不区分其他项目的用户与不存在的用户。
			result.Reason = "not_member"
			return nil
		}
		var target model.User
		if err := tx.Select("uuid", "is_active", "is_superuser", "department_id").Where("uuid = ?", userID).Take(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				result.Reason = "not_member"
				return nil
			}
			return err
		}
		slices.Sort(result.RoleIDs)
		switch {
		case !project.IsActive:
			result.Reason = "project_inactive"
		case !target.IsActive:
			result.Reason = "user_inactive"
		case target.IsSuperuser:
			result.Allowed = true
			result.Reason = "superuser"
		case result.GlobalEffect == string(model.PermissionDeny):
			result.Reason = "global_deny"
		case result.ProjectEffect == string(model.PermissionDeny):
			result.Reason = "project_deny"
		case !set[permission]:
			result.Reason = "missing"
		default:
			allowed, err := s.HasCasbinPermission(projectContext(ctx, &target, &project), &target, permission)
			if err != nil {
				return err
			}
			result.Allowed = allowed
			switch {
			case !allowed:
				result.Reason = "policy_pending"
			case result.ProjectEffect == string(model.PermissionAllow) || result.Mode == "inherited" && result.GlobalEffect == string(model.PermissionAllow):
				result.Reason = "personal"
			default:
				result.Reason = "role"
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return result, nil
}
