package database

import (
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"edo/internal/model"
)

// 角色与项目彻底解耦后，project_members 只保留访问范围。
// 升级时先把历史上绑定在项目成员上的角色并入用户角色，避免现有账号丢权限，
// 再移除 role_id 列，让成员关系不再携带任何角色信息。
func migrateProjectMemberRoles(tx *gorm.DB) error {
	if !tx.Migrator().HasTable(&model.ProjectMember{}) {
		return nil
	}
	if !tx.Migrator().HasColumn(&model.ProjectMember{}, "role_id") {
		return nil
	}
	var rows []struct {
		UserID string
		RoleID string
	}
	if err := tx.Table("project_members").Select("user_id, role_id").Where("role_id <> ''").Scan(&rows).Error; err != nil {
		return fmt.Errorf("读取历史项目成员角色失败: %w", err)
	}
	now := time.Now().UTC()
	items := make([]model.UserRole, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.UserID == "" || row.RoleID == "" {
			continue
		}
		key := row.UserID + "\x00" + row.RoleID
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		items = append(items, model.UserRole{UserID: row.UserID, RoleID: row.RoleID, CreatedAt: now})
	}
	if len(items) > 0 {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(items, 200).Error; err != nil {
			return fmt.Errorf("合并项目成员角色到用户角色失败: %w", err)
		}
	}
	if tx.Migrator().HasIndex(&model.ProjectMember{}, "idx_project_members_role_id") {
		if err := tx.Migrator().DropIndex(&model.ProjectMember{}, "idx_project_members_role_id"); err != nil {
			return fmt.Errorf("移除项目成员角色索引失败: %w", err)
		}
	}
	if err := tx.Migrator().DropColumn(&model.ProjectMember{}, "role_id"); err != nil {
		return fmt.Errorf("移除项目成员角色列失败: %w", err)
	}
	return nil
}
