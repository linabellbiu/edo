package access

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/department"
	"edo/internal/model"
)

var (
	ErrDepartmentAccessConflict     = errors.New("部门角色或权限已变化，请重新读取后确认")
	ErrInvalidDepartmentAccess      = errors.New("请提交完整有效的部门角色和权限设置")
	ErrDepartmentAccessSyncDisabled = errors.New("部门权限已保存，但策略同步失败，受影响的普通成员已停用，请勿重复提交")
	ErrDepartmentAccessSyncUnsafe   = errors.New("部门权限已保存，但未能确认旧权限已失效，请立即联系管理员，勿重复提交")
)

type DepartmentAccess struct {
	RoleIDs             []string                `json:"role_ids"`
	PermissionOverrides UserPermissionOverrides `json:"permission_overrides"`
	Revision            string                  `json:"revision"`
}

// 普通管理员只能管理自己的部门，修改整部门的权限会改变自己的授权。因此仅超级管理员可以操作。
func checkDepartmentAccessManager(tx *gorm.DB, actor *model.User, departmentID string, writing bool) error {
	scope, _ := database.DepartmentScopeFromContext(tx.Statement.Context)
	if actor == nil || !actor.IsActive || !actor.IsSuperuser || actor.ID == "" || scope.UserID != "" && scope.UserID != actor.ID {
		return ErrAccessDelegationDenied
	}
	if writing {
		// 与成员创建、调动和部门删除按同一顺序串行。
		if err := lockDefaultProjectMembership(tx); err != nil {
			return err
		}
	}
	query := tx.Select("uuid")
	if writing {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Where("uuid = ? AND is_active = ? AND is_superuser = ? AND auth_version = ? AND department_id = ?",
		actor.ID, true, true, actor.AuthVersion, actor.DepartmentID).First(&model.User{}).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAccessDelegationDenied
		}
		return err
	}
	if err := tx.Select("uuid").First(&model.Department{}, "uuid = ? AND is_active = ?", departmentID, true).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return department.ErrDepartmentNotFound
		}
		return err
	}
	return nil
}

func readDepartmentAccess(tx *gorm.DB, departmentID string) (*DepartmentAccess, error) {
	item := &DepartmentAccess{RoleIDs: []string{}}
	if err := tx.Model(&model.DepartmentRole{}).Where("department_id = ?", departmentID).Order("role_id").Pluck("role_id", &item.RoleIDs).Error; err != nil {
		return nil, err
	}
	var permissions []model.UserPermission
	if err := tx.Model(&model.DepartmentPermission{}).Select("permission", "effect").Where("department_id = ?", departmentID).Scan(&permissions).Error; err != nil {
		return nil, err
	}
	item.PermissionOverrides = userPermissionOverrides(permissions)
	item.Revision = departmentAccessRevision(departmentID, item)
	return item, nil
}

// 版本只比较部门自身的有序授权快照，不把成员个人配置或角色展开后的权限写回部门。
func departmentAccessRevision(id string, item *DepartmentAccess) string {
	data := fmt.Sprintf("%q:%q:%q:%q", id, item.RoleIDs, item.PermissionOverrides.Allow, item.PermissionOverrides.Deny)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
}

func (s *Service) DepartmentAccess(ctx context.Context, actor *model.User, departmentID string) (*DepartmentAccess, error) {
	var result *DepartmentAccess
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkDepartmentAccessManager(tx, actor, departmentID, false); err != nil {
			return err
		}
		var err error
		result, err = readDepartmentAccess(tx, departmentID)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		s.logger.WarnContext(ctx, "读取部门权限失败", "operation", "department_access", "department_id", departmentID, "err", err)
		return nil, err
	}
	return result, nil
}

func normalizeDepartmentAccess(input *DepartmentAccess) error {
	rules := &input.PermissionOverrides
	if input.RoleIDs == nil || rules.Allow == nil || rules.Deny == nil || input.Revision == "" {
		return ErrInvalidDepartmentAccess
	}
	for _, id := range input.RoleIDs {
		if id == "" || strings.TrimSpace(id) != id {
			return ErrInvalidDepartmentAccess
		}
	}
	for _, codes := range [][]string{rules.Allow, rules.Deny} {
		for _, code := range codes {
			if !IsKnown(code) {
				return ErrInvalidDepartmentAccess
			}
		}
	}
	input.RoleIDs = uniqueSorted(input.RoleIDs)
	var err error
	*rules, err = normalizeUserPermissionOverrides(*rules)
	if err != nil {
		return ErrInvalidDepartmentAccess
	}
	return nil
}

func (s *Service) SetDepartmentAccess(ctx context.Context, actor *model.User, departmentID string, input DepartmentAccess) (*DepartmentAccess, error) {
	const operation = "department_access_update"
	affected := []string{}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkDepartmentAccessManager(tx, actor, departmentID, true); err != nil {
			return err
		}
		if err := normalizeDepartmentAccess(&input); err != nil {
			return err
		}
		current, err := readDepartmentAccess(tx, departmentID)
		if err != nil {
			return err
		}
		if input.Revision != current.Revision {
			return ErrDepartmentAccessConflict
		}
		input.Revision = departmentAccessRevision(departmentID, &input)
		if input.Revision == current.Revision {
			return nil
		}
		if err := replaceDepartmentAccess(tx, departmentID, input); err != nil {
			return err
		}
		return tx.Model(&model.User{}).Where("department_id = ? AND is_superuser = ?", departmentID, false).
			Order("uuid").Pluck("uuid", &affected).Error
	})
	if err != nil {
		s.logger.WarnContext(ctx, "修改部门权限失败", "operation", operation, "department_id", departmentID, "err", err)
		return nil, err
	}
	if len(affected) == 0 {
		return &input, nil
	}
	if err := s.syncPolicyAffecting(operation, affected); err != nil {
		disableErr := s.disablePolicyMembers(ctx, func(tx *gorm.DB) *gorm.DB {
			return tx.Model(&model.User{}).Where("department_id = ?", departmentID)
		})
		s.logger.Error("部门权限策略同步失败", "operation", operation, "department_id", departmentID, "err", err, "disable_err", disableErr)
		if disableErr != nil {
			return &input, ErrDepartmentAccessSyncUnsafe
		}
		return &input, ErrDepartmentAccessSyncDisabled
	}
	return &input, nil
}

func replaceDepartmentAccess(tx *gorm.DB, departmentID string, input DepartmentAccess) error {
	if len(input.RoleIDs) > 0 {
		// 与删除角色互斥，避免校验通过后写入已删除的角色。
		var ids []string
		if err := tx.Model(&model.Role{}).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("uuid IN ?", input.RoleIDs).Pluck("uuid", &ids).Error; err != nil {
			return err
		}
		slices.Sort(ids)
		if !slices.Equal(ids, input.RoleIDs) {
			return ErrInvalidDepartmentAccess
		}
	}
	if err := tx.Where("department_id = ?", departmentID).Delete(&model.DepartmentRole{}).Error; err != nil {
		return err
	}
	if err := tx.Where("department_id = ?", departmentID).Delete(&model.DepartmentPermission{}).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	roles := make([]model.DepartmentRole, 0, len(input.RoleIDs))
	for _, id := range input.RoleIDs {
		roles = append(roles, model.DepartmentRole{DepartmentID: departmentID, RoleID: id, CreatedAt: now})
	}
	if len(roles) > 0 {
		if err := tx.Create(&roles).Error; err != nil {
			return err
		}
	}
	var permissions []model.DepartmentPermission
	for effect, codes := range map[model.PermissionEffect][]string{
		model.PermissionAllow: input.PermissionOverrides.Allow,
		model.PermissionDeny:  input.PermissionOverrides.Deny,
	} {
		for _, code := range codes {
			permissions = append(permissions, model.DepartmentPermission{
				DepartmentID: departmentID, Permission: code, Effect: effect, CreatedAt: now, UpdatedAt: now,
			})
		}
	}
	if len(permissions) > 0 {
		return tx.Create(&permissions).Error
	}
	return nil
}
