package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"edo/internal/account"
	"edo/internal/database"
	"edo/internal/model"
)

var ErrUserProjectInvalid = errors.New("只能绑定已启用的项目空间")

// UserProjectIDs 只返回用户编辑表单中的普通项目显式成员关系，不固化默认兜底。
func (s *Service) UserProjectIDs(ctx context.Context, userID string) ([]string, error) {
	ids := make([]string, 0)
	if err := s.db.WithContext(ctx).Model(&model.ProjectMember{}).Where("user_id = ? AND project_id IN (?)", userID, s.db.WithContext(ctx).Table("projects").Select("uuid").Where("is_default = ?", false)).Order("project_id ASC").Pluck("project_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("查询用户项目访问失败: %w", err)
	}
	return ids, nil
}

// AssignableProjects 列出可绑定给用户的访问范围：所有启用中的项目，不限制所属部门。
func (s *Service) AssignableProjects(ctx context.Context, user *model.User) ([]model.Project, error) {
	userID := ""
	if user != nil {
		userID = user.ID
	}
	queryCtx := allDepartmentsContext(ctx, userID)
	var result []model.Project
	if err := s.db.WithContext(queryCtx).Model(&model.Project{}).Where("is_active = ? AND is_default = ?", true, false).Order("is_default DESC, name ASC").Find(&result).Error; err != nil {
		return nil, fmt.Errorf("查询可分配项目失败: %w", err)
	}
	if result == nil {
		result = []model.Project{}
	}
	// 跨部门选择时同名项目（如各部的「默认项目」）需要用部门区分。
	if err := s.fillProjectDepartmentNames(queryCtx, result); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) replaceUserProjects(tx *gorm.DB, user *model.User, projectIDs []string) error {
	return s.replaceUserProjectsIfCurrent(tx, user, nil, projectIDs)
}

// 项目只表达“能否访问”，不绑定角色且不限制所属部门；移除成员前确认项目不会失去唯一的管理者。
func (s *Service) replaceUserProjectsIfCurrent(tx *gorm.DB, user *model.User, previous *[]string, projectIDs []string) error {
	allDeptTx := tx.WithContext(allDepartmentsContext(tx.Statement.Context, user.ID))
	if err := lockDefaultProjectMembership(allDeptTx); err != nil {
		return err
	}
	ordinaryProjects := allDeptTx.Table("projects").Select("uuid").Where("is_default = ?", false)
	wanted := make([]string, 0, len(projectIDs))
	seen := make(map[string]struct{}, len(projectIDs))
	for _, id := range projectIDs {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		wanted = append(wanted, id)
	}
	current := make([]string, 0)
	if err := allDeptTx.Model(&model.ProjectMember{}).Where("user_id = ? AND project_id IN (?)", user.ID, ordinaryProjects).Pluck("project_id", &current).Error; err != nil {
		return fmt.Errorf("查询用户当前项目访问失败: %w", err)
	}
	// 所有成员变更已持有同一把锁。这里只核对直授，部门继承变化不影响个人编辑。
	if previous != nil {
		slices.Sort(current)
		if !slices.Equal(current, uniqueSorted(*previous)) {
			return ErrProjectAuthorizationConflict
		}
	}
	lockedIDs := uniqueSorted(append(append([]string{}, current...), wanted...))
	for _, id := range lockedIDs {
		if _, err := lockProjectMembers(allDeptTx, id); err != nil {
			if errors.Is(err, ErrProjectNotFound) {
				return ErrUserProjectInvalid
			}
			return err
		}
	}
	before := make(map[string]struct{}, len(current))
	for _, id := range current {
		before[id] = struct{}{}
	}
	projects := make([]model.Project, 0, len(wanted))
	if len(wanted) > 0 {
		if err := allDeptTx.Where("uuid IN ?", wanted).Find(&projects).Error; err != nil {
			return fmt.Errorf("查询待绑定项目失败: %w", err)
		}
		if len(projects) != len(wanted) {
			return ErrUserProjectInvalid
		}
	}
	for _, project := range projects {
		if project.IsDefault {
			return ErrProjectDefaultMembership
		}
		// 允许保留此前已绑定的项目，但禁止新增绑定已停用的项目。
		if _, existed := before[project.ID]; !existed && !project.IsActive {
			return ErrUserProjectInvalid
		}
	}
	// 移除前判断目标用户此前是否真的能管理这些项目，只有会失去管理者的移除才需要阻断。
	removed := make([]string, 0, len(current))
	for _, id := range current {
		if _, ok := seen[id]; ok {
			continue
		}
		removed = append(removed, id)
	}
	if len(removed) > 0 {
		if err := allDeptTx.Where("user_id = ? AND project_id IN ?", user.ID, removed).Delete(&model.ProjectMember{}).Error; err != nil {
			return fmt.Errorf("清理用户项目访问失败: %w", err)
		}
	}
	// 保留未变化的直授行及原始加入时间。
	now := time.Now().UTC()
	members := make([]model.ProjectMember, 0, len(wanted))
	for _, id := range wanted {
		if _, exists := before[id]; exists {
			continue
		}
		members = append(members, model.ProjectMember{ProjectID: id, UserID: user.ID, CreatedAt: now})
	}
	if len(members) > 0 {
		if err := allDeptTx.Create(&members).Error; err != nil {
			return fmt.Errorf("保存用户项目访问失败: %w", err)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	var retained []string
	if err := database.EffectiveProjectMembers(allDeptTx).Where("user_id = ? AND project_id IN ?", user.ID, removed).
		Pluck("project_id", &retained).Error; err != nil {
		return err
	}
	lost := slices.DeleteFunc(removed, func(id string) bool { return slices.Contains(retained, id) })
	if len(lost) == 0 {
		return nil
	}
	if err := preserveProjectManagers(allDeptTx, lost, user.ID); err != nil {
		return err
	}
	for _, item := range []any{&model.ProjectMemberRole{}, &model.ProjectMemberPermission{}} {
		if err := allDeptTx.Where("project_id IN ? AND user_id = ?", lost, user.ID).Delete(item).Error; err != nil {
			return err
		}
	}
	return nil
}

// SetUserDepartment 复用账号调动事务及登录失效通知，随后刷新新部门的项目策略。
func (s *Service) SetUserDepartment(ctx context.Context, accounts *account.Service, userID, departmentID string) error {
	if err := accounts.SetDepartment(ctx, userID, departmentID); err != nil {
		return err
	}
	if err := s.reloadPolicy("user_department_update"); err != nil {
		return ErrProjectAuthorizationSync
	}
	return nil
}
