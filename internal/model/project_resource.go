package model

import "time"

// ProjectResourceExclusion 将项目访问入口与资源实际归属分开；不删除资源及其引用。
// 恢复保留记录并更换 UUID，防止移除、恢复后旧确认重新有效。
type ProjectResourceExclusion struct {
	RowID        uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID           string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ProjectID    string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_resource_exclusion,priority:1" json:"project_id"`
	ResourceKind string    `gorm:"type:varchar(48);not null;uniqueIndex:ux_project_resource_exclusion,priority:2" json:"resource_kind"`
	ResourceID   string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_resource_exclusion,priority:3" json:"resource_id"`
	IsRemoved    bool      `gorm:"not null;default:true" json:"is_removed"`
	CreatedBy    string    `gorm:"type:varchar(36);not null" json:"created_by"`
	CreatedAt    time.Time `gorm:"not null" json:"created_at"`
}

func (ProjectResourceExclusion) TableName() string { return "project_resource_exclusions" }
