package database

import (
	"fmt"
	"time"

	"edo/internal/model"
	"gorm.io/gorm"
)

// GlobalDefaultProjectID 沿用原默认部门初始项目的 UUID，不改变已有资源关联。
func GlobalDefaultProjectID() string {
	return DefaultProjectID(DefaultDepartmentID)
}

func migrateGlobalDefaultProject(tx *gorm.DB) error {
	return ensureGlobalDefaultProject(tx, true)
}

// 旧版可将内置项目改为普通项目，甚至停用或删除它。只恢复内置身份，不迁移任何关联数据。
func migrateFixedGlobalDefaultProject(tx *gorm.DB) error {
	if err := ensureGlobalDefaultProject(tx, false); err != nil {
		return fmt.Errorf("恢复内置全局默认项目失败: %w", err)
	}
	// 已下线的平台权限不能继续留在角色和个人授权中，否则读取授权时会遇到未知权限。
	const obsoletePermission = "project.default.set"
	if err := tx.Where("permission = ?", obsoletePermission).Delete(&model.RolePermission{}).Error; err != nil {
		return fmt.Errorf("移除角色的默认项目设置权限失败: %w", err)
	}
	if err := tx.Where("permission = ?", obsoletePermission).Delete(&model.UserPermission{}).Error; err != nil {
		return fmt.Errorf("移除用户的默认项目设置权限失败: %w", err)
	}
	return nil
}

// 仅在首次合并部门默认项目时整理历史内置说明，后续升级保留用户填写的内容。
func ensureGlobalDefaultProject(tx *gorm.DB, normalizeDescriptions bool) error {
	var projects []model.Project
	id := GlobalDefaultProjectID()
	query := tx.Model(&model.Project{})
	if !normalizeDescriptions {
		query = query.Where("uuid = ? OR department_id = ?", id, DefaultDepartmentID)
	}
	if err := query.Find(&projects).Error; err != nil {
		return err
	}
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
		if normalizeDescriptions && project.ID != id && project.ID == DefaultProjectID(project.DepartmentID) && project.Description == "部门的初始项目空间" {
			historicalIDs = append(historicalIDs, project.ID)
		}
	}
	if err := tx.Model(&model.Project{}).Where("uuid <> ? AND is_default = ?", id, true).UpdateColumn("is_default", false).Error; err != nil {
		return err
	}
	if canonical == nil {
		name := "默认项目"
		// 旧 canonical 缺失时也不重命名占用同名的用户项目。
		for suffix := 1; occupiedNames[name]; suffix++ {
			name = fmt.Sprintf("默认项目（%d）", suffix)
		}
		now := time.Now().UTC()
		canonical = &model.Project{ID: id, DepartmentID: DefaultDepartmentID, Name: name, Description: "未加入普通项目时使用的默认空间", IsActive: true, IsDefault: true, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(canonical).Error; err != nil {
			return err
		}
	}
	updates := map[string]any{}
	if !canonical.IsDefault {
		updates["is_default"] = true
	}
	if !canonical.IsActive {
		updates["is_active"] = true
	}
	if canonical.DepartmentID == "" {
		updates["department_id"] = DefaultDepartmentID
	}
	if normalizeDescriptions && canonical.Description == "部门的初始项目空间" {
		updates["description"] = "未加入普通项目时使用的默认空间"
	}
	if len(updates) > 0 {
		if err := tx.Model(&model.Project{}).Where("uuid = ?", id).UpdateColumns(updates).Error; err != nil {
			return err
		}
	}
	if len(historicalIDs) > 0 {
		return tx.Model(&model.Project{}).Where("uuid IN ?", historicalIDs).UpdateColumn("description", "").Error
	}
	return nil
}
