package database

import (
	"context"
	"fmt"
	"time"

	"edo/internal/model"
	"gorm.io/gorm"
)

// GlobalDefaultProjectID 仅用于历史迁移和初始数据。运行时默认项目可由管理员切换。
func GlobalDefaultProjectID() string {
	return DefaultProjectID(DefaultDepartmentID)
}

const DefaultProjectDescription = "未加入普通项目时使用的默认空间"

// CurrentDefaultProjectID 在调用者的事务中读取唯一默认项目，不能使用初始 UUID 兜底。
func CurrentDefaultProjectID(ctx context.Context, db *gorm.DB) (string, error) {
	if db == nil {
		return "", ErrProjectScope
	}
	scope, _ := DepartmentScopeFromContext(ctx)
	ctx = WithDepartmentScope(ctx, DepartmentScope{UserID: scope.UserID, AllDepartments: true})
	var ids []string
	if err := db.Session(&gorm.Session{NewDB: true, Context: ctx}).Model(&model.Project{}).
		Where("is_default = ?", true).Limit(2).Pluck("uuid", &ids).Error; err != nil {
		return "", fmt.Errorf("读取全局默认项目失败: %w", err)
	}
	if len(ids) != 1 || ids[0] == "" {
		return "", ErrProjectScope
	}
	return ids[0], nil
}

func migrateGlobalDefaultProject(tx *gorm.DB) error {
	var projects []model.Project
	if err := tx.Find(&projects).Error; err != nil {
		return err
	}
	id := GlobalDefaultProjectID()
	var canonical *model.Project
	occupiedNames := make(map[string]bool)
	var historicalIDs []string
	for i := range projects {
		project := &projects[i]
		if project.ID == id {
			canonical = project
		}
		if project.DepartmentID == DefaultDepartmentID {
			occupiedNames[project.Name] = true
		}
		if project.ID != id && project.ID == DefaultProjectID(project.DepartmentID) && project.Description == "部门的初始项目空间" {
			historicalIDs = append(historicalIDs, project.ID)
		}
	}
	if canonical == nil {
		name := "默认项目"
		// 旧 canonical 缺失时也不重命名占用同名的用户项目。
		for suffix := 1; occupiedNames[name]; suffix++ {
			name = fmt.Sprintf("默认项目（%d）", suffix)
		}
		now := time.Now().UTC()
		canonical = &model.Project{ID: id, DepartmentID: DefaultDepartmentID, Name: name, Description: DefaultProjectDescription, IsActive: true, IsDefault: true, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(canonical).Error; err != nil {
			return err
		}
	}
	// 只收敛默认标记；原部门项目及其成员、资源、名称、时间均原样保留。
	if err := tx.Model(&model.Project{}).Where("uuid <> ? AND is_default = ?", id, true).UpdateColumn("is_default", false).Error; err != nil {
		return err
	}
	updates := map[string]any{"is_default": true}
	if canonical.DepartmentID == "" {
		updates["department_id"] = DefaultDepartmentID
	}
	if canonical.Description == "部门的初始项目空间" {
		updates["description"] = DefaultProjectDescription
	}
	if err := tx.Model(&model.Project{}).Where("uuid = ?", id).UpdateColumns(updates).Error; err != nil {
		return err
	}
	if len(historicalIDs) > 0 {
		return tx.Model(&model.Project{}).Where("uuid IN ?", historicalIDs).UpdateColumn("description", "").Error
	}
	return nil
}
