package model

import "time"

// ApplicationProjectAssignment 只授予目标项目访问应用的入口，不改变应用与依赖的归属。
// 撤销删除关联，再次分配使用新的 UUID，旧运行不能复用重新授予的访问资格。
type ApplicationProjectAssignment struct {
	RowID           uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID              string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ApplicationID   string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_application_project_assignment,priority:1;index:idx_application_assignment_target,priority:2" json:"application_id"`
	TargetProjectID string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_application_project_assignment,priority:2;index:idx_application_assignment_target,priority:1" json:"target_project_id"`
	CreatedBy       string    `gorm:"type:varchar(36);not null;index" json:"created_by"`
	CreatedAt       time.Time `gorm:"not null" json:"created_at"`
}

func (ApplicationProjectAssignment) TableName() string { return "application_project_assignments" }
