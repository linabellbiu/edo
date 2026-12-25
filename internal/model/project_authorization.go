package model

import "time"

// 以下旧表只为保留历史迁移与存量数据，运行时不再读取或写入。
type ProjectAuthorization struct {
	RowID     uint64    `gorm:"column:id;primaryKey;autoIncrement"`
	ID        string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID string    `gorm:"type:varchar(36);not null;uniqueIndex"`
	Revision  string    `gorm:"type:varchar(36);not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

func (ProjectAuthorization) TableName() string { return "project_authorizations" }

type ProjectMemberRole struct {
	RowID     uint64    `gorm:"column:id;primaryKey;autoIncrement"`
	ID        string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_member_role"`
	UserID    string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_member_role;index"`
	RoleID    string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_member_role;index"`
	CreatedAt time.Time `gorm:"not null"`
}

func (ProjectMemberRole) TableName() string { return "project_member_roles" }

type ProjectMemberPermission struct {
	RowID      uint64           `gorm:"column:id;primaryKey;autoIncrement"`
	ID         string           `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID  string           `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_member_permission"`
	UserID     string           `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_member_permission;index"`
	Permission string           `gorm:"type:varchar(96);not null;uniqueIndex:ux_project_member_permission"`
	Effect     PermissionEffect `gorm:"type:varchar(8);not null"`
	CreatedAt  time.Time        `gorm:"not null"`
}

func (ProjectMemberPermission) TableName() string { return "project_member_permissions" }
