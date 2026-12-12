package model

import "time"

// Organization 只保存当前公司的资料，不提供跨公司租户切换。
type Organization struct {
	RowID       uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID          string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	Name        string    `gorm:"type:varchar(96);not null" json:"name"`
	Description string    `gorm:"type:varchar(255);not null" json:"description"`
	UpdatedAt   time.Time `gorm:"not null" json:"updated_at"`
}

func (Organization) TableName() string { return "organizations" }

type Project struct {
	RowID          uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	DepartmentName string    `gorm:"-" json:"department_name"`
	ID             string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	DepartmentID   string    `gorm:"type:varchar(36);not null;index;uniqueIndex:ux_projects_department_name,priority:1" json:"department_id"`
	Name           string    `gorm:"type:varchar(96);not null;uniqueIndex:ux_projects_department_name,priority:2" json:"name"`
	Description    string    `gorm:"type:varchar(255);not null" json:"description"`
	IsActive       bool      `gorm:"not null" json:"is_active"`
	IsDefault      bool      `gorm:"not null" json:"is_default"`
	CreatedAt      time.Time `gorm:"not null" json:"created_at"`
	UpdatedAt      time.Time `gorm:"not null" json:"updated_at"`
}

func (Project) TableName() string { return "projects" }

// ProjectDepartment 是对直属成员的显式项目授权，独立于项目的资源归属部门。
type ProjectDepartment struct {
	RowID        uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ProjectID    string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_department_identity,priority:1" json:"project_id"`
	DepartmentID string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_department_identity,priority:2;index" json:"department_id"`
	CreatedAt    time.Time `gorm:"not null" json:"created_at"`
}

func (ProjectDepartment) TableName() string { return "project_departments" }

// ProjectMember 只保存用户的个人项目授权，部门继承不写入此表。
// 继承模式使用全局授权，独立模式使用该项目的成员角色和例外；成员资格本身不授予业务权限。
type ProjectMember struct {
	RowID     uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ProjectID string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_member_identity" json:"project_id"`
	UserID    string    `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_member_identity;index" json:"user_id"`
	CreatedAt time.Time `gorm:"not null" json:"created_at"`
}

func (ProjectMember) TableName() string { return "project_members" }
