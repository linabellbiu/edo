package model

import "time"

// GitCredential 保存 Git 令牌或 SSH 私钥。ProjectID 为空时归 UserID 本人，
// 否则归项目，UserID 仅记录创建人。项目内的名称唯一性不随创建人改变。
type GitCredential struct {
	RowID            uint64      `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID               string      `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID        string      `gorm:"type:varchar(36);not null;default:'';uniqueIndex:ux_git_credentials_scope_name,priority:1"`
	UserID           string      `gorm:"type:varchar(36);not null;index;uniqueIndex:ux_git_credentials_scope_name,priority:2,expression:(CASE WHEN project_id = '' THEN user_id ELSE '' END)"`
	Name             string      `gorm:"type:varchar(128);not null;uniqueIndex:ux_git_credentials_scope_name,priority:3"`
	Provider         GitProvider `gorm:"type:varchar(16);not null;index"`
	AuthType         GitAuthType `gorm:"type:varchar(16);not null"`
	Username         string      `gorm:"type:varchar(255);not null;default:''"`
	SecretCiphertext string      `gorm:"type:text;not null"`
	SecretHint       string      `gorm:"type:varchar(16);not null;default:''"`
	CreatedAt        time.Time   `gorm:"not null"`
	UpdatedAt        time.Time   `gorm:"not null"`
}

func (GitCredential) TableName() string { return "git_credentials" }

const (
	GitCredentialPersonal = "personal"
	GitCredentialProject  = "project"
)

func (c GitCredential) Scope() string {
	if c.ProjectID != "" {
		return GitCredentialProject
	}
	return GitCredentialPersonal
}
