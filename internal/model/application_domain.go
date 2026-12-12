package model

import "time"

// DomainRegistrationPolicy 随 DNS 区域配置。已有绑定时冻结网关身份和解析目标。
type DomainRegistrationPolicy struct {
	RowID             uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"-"`
	ID                string    `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"-"`
	ProjectID         string    `gorm:"size:36;not null;uniqueIndex:ux_registration_project_zone,priority:1" json:"-"`
	DepartmentID      string    `gorm:"size:36;not null;index" json:"-"`
	DomainID          string    `gorm:"size:36;not null;uniqueIndex:ux_registration_project_zone,priority:2;index" json:"-"`
	Enabled           bool      `json:"enabled"`
	Subdomain         string    `gorm:"size:63" json:"subdomain"`
	RecordType        string    `gorm:"size:8" json:"record_type"`
	RecordValue       string    `gorm:"size:253" json:"record_value"`
	Gateway           string    `gorm:"size:16" json:"gateway"`
	HostID            string    `gorm:"size:36;index" json:"host_id"`
	HostIdentity      string    `gorm:"size:64" json:"-"`
	LocalUpstreamHost string    `json:"local_upstream_host"`
	ConfigDir         string    `gorm:"size:512" json:"config_dir"`
	AdminURL          string    `gorm:"type:text" json:"admin_url"`
	AdminCipher       string    `gorm:"type:text" json:"-"`
	HasAdminKey       bool      `gorm:"-" json:"has_admin_key"`
	CertificateID     string    `gorm:"size:36;index" json:"certificate_id"`
	ManagedBy         string    `gorm:"size:36" json:"-"`
	TLS               bool      `json:"tls"`
	Email             string    `gorm:"size:254" json:"email"`
	DirectoryURL      string    `gorm:"type:text" json:"directory_url"`
	AccountCipher     string    `gorm:"type:text" json:"-"`
	Version           uint64    `json:"version"`
	CreatedAt         time.Time `json:"-"`
	UpdatedAt         time.Time `json:"-"`
}

// ApplicationDomain 的处理中间状态随步骤落库，清理成功前不允许复用同名记录。
type ApplicationDomain struct {
	RowID                uint64     `gorm:"column:id;primaryKey;autoIncrement" json:"-"`
	ID                   string     `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex" json:"id"`
	ProjectID            string     `gorm:"size:36;not null;index" json:"-"`
	DepartmentID         string     `gorm:"size:36;not null;index" json:"-"`
	ApplicationID        string     `gorm:"size:36;not null;uniqueIndex:ux_workflow_domain_task,priority:1" json:"-"`
	WorkflowID           string     `gorm:"size:36;not null;default:'';uniqueIndex:ux_workflow_domain_task,priority:2" json:"workflow_id"`
	NodeID               string     `gorm:"size:64;not null;default:'';uniqueIndex:ux_workflow_domain_task,priority:3" json:"node_id"`
	PipelineRunID        string     `gorm:"size:36;not null;default:''" json:"pipeline_run_id"`
	DeployNodeID         string     `gorm:"size:64;not null;default:''" json:"deploy_node_id"`
	DeploymentID         string     `gorm:"size:36;not null;default:'';index" json:"deployment_id"`
	DomainID             string     `gorm:"size:36;not null;index" json:"domain_id"`
	Name                 string     `gorm:"size:253;not null;uniqueIndex" json:"name"`
	URL                  string     `gorm:"size:280" json:"url"`
	TargetID             string     `gorm:"size:96" json:"target_id"`
	Upstream             string     `gorm:"type:text" json:"-"`
	Status               string     `gorm:"size:24;index" json:"status"`
	Message              string     `gorm:"size:255" json:"message"`
	SourcePlanID         string     `gorm:"size:36" json:"-"`
	SourceTargetID       string     `gorm:"size:36" json:"-"`
	SourceEnvironmentID  string     `gorm:"size:36;not null;default:''" json:"-"`
	DNSPhase             string     `gorm:"size:16" json:"-"`
	RecordID             string     `gorm:"size:64" json:"-"`
	MarkerID             string     `gorm:"size:64" json:"-"`
	GatewayStarted       bool       `json:"-"`
	CertificateRevision  string     `gorm:"size:36" json:"-"`
	CertificateCipher    string     `gorm:"type:text" json:"-"`
	CertificateExpiresAt *time.Time `json:"certificate_expires_at,omitempty"`
	RenewAt              *time.Time `json:"-"`
	RequestedBy          string     `gorm:"size:36" json:"-"`
	NextAttempt          time.Time  `gorm:"index" json:"-"`
	Claim                string     `gorm:"size:36" json:"-"`
	ClaimUntil           *time.Time `json:"-"`
	CreatedAt            time.Time  `json:"-"`
	UpdatedAt            time.Time  `json:"-"`
}
