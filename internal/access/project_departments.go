package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/database"
	"edo/internal/model"
)

var (
	ErrProjectDepartment     = errors.New("请选择有效的部门和已启用的普通项目")
	ErrProjectDepartmentSelf = errors.New("不能调整自己所在部门的项目授权")
)

type ProjectDepartmentChoice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IsActive bool   `json:"is_active"`
	Assigned bool   `json:"assigned"`
}

type DepartmentProjectChoice struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	DepartmentName  string   `json:"department_name"`
	IsActive        bool     `json:"is_active"`
	Assigned        bool     `json:"assigned"`
	DirectUsernames []string `json:"direct_usernames" gorm:"-"`
}

const departmentProjectFields = "p.uuid AS id, p.name, d.name AS department_name, p.is_active, (pd.id IS NOT NULL) AS assigned"

// 部门与项目两端使用同一组可管理项目。所属部门只限定管理范围，不自动赋予业务访问。
func (s *Service) departmentProjectQuery(tx *gorm.DB, actor *model.User, departmentID, projectID string) (*gorm.DB, error) {
	current, err := s.projectMemberManager(tx, actor)
	if err != nil {
		return nil, err
	}
	if !current.IsSuperuser && current.DepartmentID == departmentID {
		return nil, ErrProjectDepartmentSelf
	}
	var department model.Department
	if err := tx.Select("uuid", "is_active").First(&department, "uuid = ?", departmentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProjectDepartment
		}
		return nil, err
	}
	query := tx.Table("projects p").
		Joins("JOIN departments d ON d.uuid = p.department_id").
		Joins("LEFT JOIN project_departments pd ON pd.project_id = p.uuid AND pd.department_id = ?", departmentID).
		Where("p.is_default = FALSE")
	if !current.IsSuperuser {
		members := database.EffectiveProjectMembers(tx).Select("project_id").Where("user_id = ?", current.ID)
		query = query.Where("p.department_id = ? OR p.uuid IN (?)", current.DepartmentID, members)
	}
	if projectID != "" {
		query = query.Where("p.uuid = ?", projectID)
	} else {
		query = query.Where("p.is_active = TRUE OR pd.id IS NOT NULL")
	}
	if !department.IsActive {
		query = query.Where("pd.id IS NOT NULL")
	}
	return query, nil
}

func (s *Service) DepartmentProjects(ctx context.Context, actor *model.User, departmentID string) ([]DepartmentProjectChoice, error) {
	tx := s.db.WithContext(allDepartmentsContext(ctx, actor.ID))
	query, err := s.departmentProjectQuery(tx, actor, departmentID, "")
	var rows []struct {
		DepartmentProjectChoice
		Username string
	}
	if err == nil {
		// 在可管理项目内只列本部门直属账号，个人直授不改变部门勾选，也不参与部门写入。
		direct := tx.Table("project_members pm").Select("pm.project_id, u.username").
			Joins("JOIN users u ON u.uuid = pm.user_id").Where("u.department_id = ?", departmentID)
		err = query.Select(departmentProjectFields+", personal.username").
			Joins("LEFT JOIN (?) personal ON personal.project_id = p.uuid", direct).
			Order("p.name, d.name, p.uuid, personal.username").Scan(&rows).Error
	}
	if err != nil {
		s.logger.WarnContext(ctx, "读取部门项目失败", "operation", "department_projects", "user_id", actor.ID, "department_id", departmentID, "err", err)
		return nil, err
	}
	items := []DepartmentProjectChoice{}
	for _, row := range rows {
		if len(items) == 0 || items[len(items)-1].ID != row.ID {
			row.DirectUsernames = []string{}
			items = append(items, row.DepartmentProjectChoice)
		}
		if row.Username != "" {
			item := &items[len(items)-1]
			item.DirectUsernames = append(item.DirectUsernames, row.Username)
		}
	}
	return items, nil
}

// 部门页按已读集合比较后批量保存。项目页只改变一个关联，避免覆盖其他项目的编辑。
func (s *Service) SetDepartmentProjects(ctx context.Context, actor *model.User, departmentID string, previous, wanted []string) error {
	return s.changeDepartmentProjects(ctx, actor, departmentID, "", previous, wanted)
}

func (s *Service) SetProjectDepartment(ctx context.Context, actor *model.User, projectID, departmentID string, add bool) error {
	if projectID == "" {
		return ErrProjectNotFound
	}
	var wanted []string
	if add {
		wanted = []string{projectID}
	}
	return s.changeDepartmentProjects(ctx, actor, departmentID, projectID, nil, wanted)
}

func (s *Service) changeDepartmentProjects(ctx context.Context, actor *model.User, departmentID, projectID string, previous, wanted []string) (err error) {
	defer func() {
		if err != nil {
			s.logger.WarnContext(ctx, "修改部门项目失败", "operation", "department_projects_update", "user_id", actor.ID, "department_id", departmentID, "project_id", projectID, "err", err)
		}
	}()
	for _, ids := range [][]string{previous, wanted} {
		for _, id := range ids {
			if strings.TrimSpace(id) != id || id == "" {
				return ErrProjectDepartment
			}
		}
	}
	if departmentID == "" {
		return ErrProjectDepartment
	}
	wanted = uniqueSorted(wanted)
	if projectID == database.GlobalDefaultProjectID() || slices.Contains(wanted, database.GlobalDefaultProjectID()) {
		return ErrProjectDefaultMembership
	}
	affected := []string{}
	err = s.db.WithContext(allDepartmentsContext(ctx, actor.ID)).Transaction(func(tx *gorm.DB) error {
		if err := lockDefaultProjectMembership(tx); err != nil {
			return err
		}
		// 批量修改与项目启停、删除串行，保留未管理项目的关联。
		ids := uniqueSorted(append(slices.Clone(wanted), previous...))
		if projectID != "" {
			ids = []string{projectID}
		}
		if len(ids) > 0 {
			var locked []string
			if err := tx.Model(&model.Project{}).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("uuid IN ?", ids).Order("uuid").Pluck("uuid", &locked).Error; err != nil {
				return err
			}
		}
		query, err := s.departmentProjectQuery(tx, actor, departmentID, projectID)
		if err != nil {
			return err
		}
		var items []DepartmentProjectChoice
		if err := query.Select(departmentProjectFields).Scan(&items).Error; err != nil {
			return err
		}
		if projectID != "" && len(items) == 0 {
			return ErrProjectNotFound
		}
		available := make(map[string]DepartmentProjectChoice, len(items))
		var existing []string
		for _, item := range items {
			available[item.ID] = item
			if item.Assigned {
				existing = append(existing, item.ID)
			}
		}
		slices.Sort(existing)
		if projectID == "" && !slices.Equal(existing, uniqueSorted(previous)) {
			return ErrProjectAuthorizationConflict
		}
		var added []model.ProjectDepartment
		var removed []string
		now := time.Now().UTC()
		for _, id := range wanted {
			item, ok := available[id]
			if !ok {
				return ErrAccessDelegationDenied
			}
			if item.Assigned {
				continue
			}
			if !item.IsActive {
				return ErrProjectDepartment
			}
			added = append(added, model.ProjectDepartment{DepartmentID: departmentID, ProjectID: id, CreatedAt: now})
		}
		for _, id := range existing {
			if _, ok := slices.BinarySearch(wanted, id); !ok {
				removed = append(removed, id)
			}
		}
		if len(added) == 0 && len(removed) == 0 {
			return nil
		}
		if err := tx.Model(&model.User{}).Where("department_id = ?", departmentID).Order("uuid").Pluck("uuid", &affected).Error; err != nil {
			return err
		}
		if len(removed) > 0 {
			if err := revokeDepartmentProjects(tx, departmentID, removed, actor.IsSuperuser); err != nil {
				return err
			}
		}
		if len(added) > 0 {
			return tx.CreateInBatches(&added, 200).Error
		}
		return nil
	})
	if err != nil || len(affected) == 0 {
		return err
	}
	if err := s.syncPolicyAffecting("department_projects_update", affected); err != nil {
		return ErrProjectAuthorizationSync
	}
	return nil
}

func revokeDepartmentProjects(tx *gorm.DB, departmentID string, projectIDs []string, superuser bool) error {
	// 撤销前用同一批有效成员判断是否会移除最后一名管理员，保留超管恢复入口。
	if !superuser {
		var managers []struct {
			ProjectID string
			Retained  bool
		}
		err := database.EffectiveProjectMembers(tx).
			Select("DISTINCT project_members.project_id, (project_members.direct_access OR u.department_id <> ?) AS retained", departmentID).
			Joins("JOIN users u ON u.uuid = project_members.user_id").
			Where("project_members.project_id IN ? AND project_members.user_id IN (?)", projectIDs, activeMemberManagers(tx)).
			Scan(&managers).Error
		if err != nil {
			return err
		}
		byProject := map[string]bool{}
		for _, m := range managers {
			byProject[m.ProjectID] = byProject[m.ProjectID] || m.Retained
		}
		for _, remains := range byProject {
			if !remains {
				return ErrProjectLastOwner
			}
		}
	}
	if err := tx.Where("department_id = ? AND project_id IN ?", departmentID, projectIDs).Delete(&model.ProjectDepartment{}).Error; err != nil {
		return err
	}
	// 每名用户只有一个直属部门。撤销后仍有个人直授的成员保留独立角色和例外。
	for _, record := range []interface{ TableName() string }{&model.ProjectMemberRole{}, &model.ProjectMemberPermission{}} {
		table := record.TableName()
		if err := tx.Where("project_id IN ? AND user_id IN (?)", projectIDs, tx.Model(&model.User{}).Select("uuid").Where("department_id = ?", departmentID)).
			Where("NOT EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = " + table + ".project_id AND pm.user_id = " + table + ".user_id)").
			Delete(record).Error; err != nil {
			return fmt.Errorf("清理已退出项目的部门成员授权失败: %w", err)
		}
	}
	return nil
}
