package model

import "time"

// HostBandwidthPolicy 的配置版本与运行快照分开更新，采样不使编辑中的表单失效。
type HostBandwidthPolicy struct {
	RowID          uint64     `gorm:"column:id;primaryKey;autoIncrement"`
	ID             string     `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	PrimaryID      string     `gorm:"type:varchar(36);not null;uniqueIndex:ux_host_bandwidth_scope"`
	DepartmentID   string     `gorm:"type:varchar(36);not null;uniqueIndex:ux_host_bandwidth_scope"`
	ActorID        string     `gorm:"type:varchar(36);not null"`
	ContextProject string     `gorm:"type:varchar(36);not null"`
	Data           string     `gorm:"type:jsonb;not null"`
	NextCheck      *time.Time `gorm:"index"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// 主机及其别名在启用、清理期间只能参加一个策略。指纹同时固定远程主机身份。
type HostBandwidthBinding struct {
	RowID       uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	HostID      string `gorm:"type:varchar(36);not null;uniqueIndex"`
	PrimaryID   string `gorm:"type:varchar(36);not null;index"`
	Fingerprint string `gorm:"type:varchar(128);not null;uniqueIndex"`
	// 可选的 Linux 启动与网络命名空间标识，防止同一出口通过不同连接参与多份策略。
	NetworkIdentity *string `gorm:"type:varchar(80);uniqueIndex"`
}
