package model

import "time"

// ApplicationLifetime 按应用原件记录期限。未配置的应用默认长期，不为存量应用生成记录。
type ApplicationLifetime struct {
	RowID         uint64     `gorm:"column:id;primaryKey;autoIncrement" json:"-"`
	ID            string     `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"-"`
	DepartmentID  string     `gorm:"type:varchar(36);not null;index" json:"-"`
	ProjectID     string     `gorm:"type:varchar(36);not null;index" json:"-"`
	ApplicationID string     `gorm:"type:varchar(36);not null;uniqueIndex" json:"application_id"`
	Term          string     `gorm:"type:varchar(16);not null" json:"term"`
	ChannelIDs    []string   `gorm:"type:text;serializer:json;not null" json:"channel_ids"`
	Version       uint64     `gorm:"not null" json:"version"`
	ExpiresAt     *time.Time `gorm:"index" json:"expires_at,omitempty"`
	ExpiredAt     *time.Time `json:"expired_at,omitempty"`
	RemindAt      *time.Time `gorm:"index" json:"-"`
	RemindedAt    *time.Time `json:"reminded_at,omitempty"`
	UpdatedBy     string     `gorm:"type:varchar(36);not null" json:"-"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (ApplicationLifetime) TableName() string { return "application_lifetimes" }
