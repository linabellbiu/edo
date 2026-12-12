package access

import (
	"context"
	"errors"
	"time"

	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrProjectDefaultChanged     = errors.New("全局默认项目已变更，请刷新后重试")
	ErrProjectDefaultTarget      = errors.New("请选择已启用且所属部门已启用的项目")
	ErrProjectDefaultUnavailable = errors.New("设置全局默认项目失败，请稍后重试")
)

// SetGlobalDefaultProject 仅变更兜底项目，不转移成员、角色或业务资源。
func (s *Service) SetGlobalDefaultProject(ctx context.Context, actor *model.User, id, expectedDefaultID string, record audit.RecordInput) (result model.Project, err error) {
	const operation = "project_default_set"
	var actorID string
	defer func() {
		if err == nil {
			return
		}
		s.logger.WarnContext(ctx, "设置全局默认项目失败", "operation", operation, "user_id", actorID, "project_id", id, "expected_default_id", expectedDefaultID, "err", err)
		for _, known := range []error{ErrAccessDelegationDenied, ErrProjectNotFound, ErrProjectDefaultChanged, ErrProjectDefaultTarget, ErrProjectAuthorizationSync} {
			if errors.Is(err, known) {
				err = known
				return
			}
		}
		err = ErrProjectDefaultUnavailable
	}()
	if actor == nil || actor.ID == "" {
		return result, ErrAccessDelegationDenied
	}
	actorID = actor.ID
	if scope, ok := database.DepartmentScopeFromContext(ctx); ok && scope.UserID != "" && scope.UserID != actorID {
		return result, ErrAccessDelegationDenied
	}
	allowed, err := s.HasCasbinPermission(ctx, actor, PermissionProjectDefaultSet)
	if err != nil {
		return result, err
	}
	if !allowed {
		return result, ErrAccessDelegationDenied
	}
	queryCtx := allDepartmentsContext(ctx, actorID)
	err = s.db.WithContext(queryCtx).Transaction(func(tx *gorm.DB) error {
		if err := lockDefaultProjectMembership(tx); err != nil {
			return err
		}
		lock := clause.Locking{Strength: "UPDATE"}
		var projects []model.Project
		if err := tx.Clauses(lock).Where("is_default = ? OR uuid = ?", true, id).
			Order("uuid ASC").Limit(3).Find(&projects).Error; err != nil {
			return err
		}
		var previous, target model.Project
		for _, project := range projects {
			if project.IsDefault {
				if previous.ID != "" {
					return ErrProjectDefaultChanged
				}
				previous = project
			} else {
				target = project
			}
		}
		if previous.ID == "" || previous.ID != expectedDefaultID || previous.ID == id {
			return ErrProjectDefaultChanged
		}
		if target.ID == "" {
			return ErrProjectNotFound
		}
		if !target.IsActive {
			return ErrProjectDefaultTarget
		}
		var dept model.Department
		if err := tx.Clauses(lock).First(&dept, "uuid = ? AND is_active = ?", target.DepartmentID, true).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrProjectDefaultTarget
			}
			return err
		}
		// 等待项目和部门行锁期间可能撤权，在写入前使用当前事务核对真实身份和授权。
		if actor.IsSuperuser {
			var current model.User
			if err := tx.Clauses(lock).Select("uuid").Where("uuid = ? AND auth_version = ? AND department_id = ? AND is_superuser = ? AND is_active = ?",
				actorID, actor.AuthVersion, actor.DepartmentID, true, true).Take(&current).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAccessDelegationDenied
				}
				return err
			}
		} else {
			allowed, err := s.currentPlatformPermissionInDB(ctx, tx, actor, PermissionProjectDefaultSet)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrAccessDelegationDenied
			}
		}
		now := time.Now().UTC()
		changes := map[string]any{"is_default": false, "updated_at": now}
		if previous.Description == database.DefaultProjectDescription {
			changes["description"] = ""
		}
		old := tx.Model(&model.Project{}).Where("uuid = ? AND is_default = ?", previous.ID, true).Updates(changes)
		if old.Error != nil {
			return old.Error
		}
		if old.RowsAffected != 1 {
			return ErrProjectDefaultChanged
		}
		next := tx.Model(&model.Project{}).Where("uuid = ? AND is_default = ? AND is_active = ?", id, false, true).
			Updates(map[string]any{"is_default": true, "updated_at": now})
		if next.Error != nil {
			return next.Error
		}
		if next.RowsAffected != 1 {
			return ErrProjectDefaultChanged
		}
		record.ActorUserID = actorID
		record.Action = PermissionProjectDefaultSet
		record.ResourceType = "project"
		record.ResourceID = id
		record.Result = model.AuditSucceeded
		record.Metadata = map[string]any{"operation": operation, "previous_default_id": previous.ID, "default_id": id}
		auditCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actorID, DepartmentID: target.DepartmentID, ProjectID: id, AllDepartments: actor.IsSuperuser})
		if err := audit.NewService(tx).Record(auditCtx, record); err != nil {
			return err
		}
		target.IsDefault, target.UpdatedAt, target.DepartmentName = true, now, dept.Name
		result = target
		return nil
	})
	if err != nil {
		return model.Project{}, err
	}
	if err := s.syncPolicy(operation); err != nil {
		return result, ErrProjectAuthorizationSync
	}
	return result, nil
}
