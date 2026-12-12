package model

import "time"

// DomainCertificate 独立于应用和网关。同一区域可按项目管理多个签发范围。
type DomainCertificate struct {
	RowID               uint64              `gorm:"column:id;primaryKey;autoIncrement" json:"-"`
	ID                  string              `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ProjectID           string              `gorm:"size:36;not null;uniqueIndex:ux_project_certificate,priority:1" json:"-"`
	DepartmentID        string              `gorm:"size:36;not null;index" json:"-"`
	DomainID            string              `gorm:"size:36;not null;index" json:"-"`
	Prefix              string              `gorm:"size:253" json:"prefix"`
	Name                string              `gorm:"size:253;not null;uniqueIndex:ux_project_certificate,priority:2" json:"name"`
	Email               string              `gorm:"size:254" json:"email"`
	DirectoryURL        string              `json:"directory_url"`
	AccountCipher       string              `json:"-"`
	CertificateRevision string              `gorm:"size:36" json:"-"`
	CertificateCipher   string              `json:"-"`
	ManagedBy           string              `gorm:"size:36;not null" json:"-"`
	Permission          string              `gorm:"size:64;not null" json:"-"`
	Status              string              `gorm:"size:24" json:"status"`
	Message             string              `gorm:"size:255" json:"message"`
	ExpiresAt           *time.Time          `json:"expires_at,omitempty"`
	RenewAt             *time.Time          `json:"renew_at,omitempty"`
	NextAttempt         time.Time           `gorm:"index" json:"-"`
	Claim               string              `gorm:"size:36" json:"-"`
	ClaimUntil          *time.Time          `json:"-"`
	Version             uint64              `json:"version"`
	CreatedAt           time.Time           `json:"-"`
	UpdatedAt           time.Time           `json:"-"`
	Targets             []CertificateTarget `gorm:"-" json:"targets"`
	InUse               bool                `gorm:"-" json:"in_use"`
}

// CertificateTarget 使用独立身份标记远端归属，移除配置不会删除已分发的文件和资源。
type CertificateTarget struct {
	RowID         uint64     `gorm:"column:id;primaryKey;autoIncrement" json:"-"`
	ID            string     `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ProjectID     string     `gorm:"size:36;not null;index" json:"-"`
	DepartmentID  string     `gorm:"size:36;not null;index" json:"-"`
	CertificateID string     `gorm:"size:36;not null;index" json:"-"`
	Kind          string     `gorm:"size:16" json:"kind"`
	HostID        string     `gorm:"size:36;index" json:"host_id,omitempty"`
	Identity      string     `gorm:"size:64" json:"-"`
	CertPath      string     `json:"cert_path,omitempty"`
	KeyPath       string     `json:"key_path,omitempty"`
	AdminURL      string     `json:"admin_url,omitempty"`
	AdminCipher   string     `json:"-"`
	HasAdminKey   bool       `gorm:"-" json:"has_admin_key"`
	ClusterID     string     `gorm:"size:36;index" json:"cluster_id,omitempty"`
	Namespace     string     `gorm:"size:63" json:"namespace,omitempty"`
	SecretName    string     `gorm:"size:253" json:"secret_name,omitempty"`
	Status        string     `gorm:"size:24" json:"status"`
	Message       string     `gorm:"size:255" json:"message"`
	SyncedAt      *time.Time `json:"synced_at,omitempty"`
}
