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
		canonical = &model.Project{ID: id, DepartmentID: DefaultDepartmentID, Name: name, Description: "未加入普通项目时使用的默认空间", IsActive: true, IsDefault: true, CreatedAt: now, UpdatedAt: now}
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
		updates["description"] = "未加入普通项目时使用的默认空间"
	}
	if err := tx.Model(&model.Project{}).Where("uuid = ?", id).UpdateColumns(updates).Error; err != nil {
		return err
	}
	if len(historicalIDs) > 0 {
		return tx.Model(&model.Project{}).Where("uuid IN ?", historicalIDs).UpdateColumn("description", "").Error
	}
	return nil
}
