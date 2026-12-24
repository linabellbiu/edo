package model

import "time"

// ProjectInfrastructureAuthorization 的缺省记录表示继承部门范围；只在明确保存后建立独立授权。
type ProjectInfrastructureAuthorization struct {
	RowID     uint64    `gorm:"column:id;primaryKey;autoIncrement"`
	ID        string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID string    `gorm:"type:varchar(36);not null;uniqueIndex"`
	Revision  uint64    `gorm:"not null"`
	UpdatedBy string    `gorm:"type:varchar(36);not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

func (ProjectInfrastructureAuthorization) TableName() string {
	return "project_infrastructure_authorizations"
}

// 主机组不参与授权，冻结准确主机身份。
type ProjectInfrastructureHostGrant struct {
	RowID     uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	ID        string `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID string `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_infrastructure_host"`
	HostID    string `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_infrastructure_host"`
	// 仅显式添加其他部门的主机时固定双方归属。旧记录的空值不能扩大部门范围。
	SourceDepartmentID string `gorm:"type:varchar(36);not null;default:''"`
	TargetDepartmentID string `gorm:"type:varchar(36);not null;default:''"`
}

func (ProjectInfrastructureHostGrant) TableName() string { return "project_infrastructure_host_grants" }

type ProjectInfrastructureClusterGrant struct {
	RowID         uint64   `gorm:"column:id;primaryKey;autoIncrement"`
	ID            string   `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID     string   `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_infrastructure_cluster"`
	ClusterID     string   `gorm:"type:varchar(36);not null;uniqueIndex:ux_project_infrastructure_cluster"`
	AllNamespaces bool     `gorm:"not null"`
	Namespaces    []string `gorm:"serializer:json;type:text;not null"`
}

func (ProjectInfrastructureClusterGrant) TableName() string {
	return "project_infrastructure_cluster_grants"
}
