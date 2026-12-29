package model

import (
	"encoding/json"
	"time"
)

type JobStatus string

const (
	JobPending   JobStatus = "pending"
	JobRunning   JobStatus = "running"
	JobSucceeded JobStatus = "succeeded"
	JobFailed    JobStatus = "failed"
	JobCanceled  JobStatus = "canceled"
)

type Job struct {
	RowID          uint64          `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	ID             string          `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	DepartmentID   string          `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index"`
	ProjectID      string          `gorm:"type:varchar(36);not null;default:'';index" json:"project_id"`
	Kind           string          `gorm:"type:varchar(64);not null;index"`
	Subject        string          `gorm:"type:varchar(128);not null"`
	Status         JobStatus       `gorm:"type:varchar(16);not null;index"`
	Payload        json.RawMessage `gorm:"type:jsonb;not null"`
	IdempotencyKey *string         `gorm:"type:varchar(128);uniqueIndex"`
	Attempt        int             `gorm:"not null;default:0"`
	MaxAttempts    int             `gorm:"not null"`
	IsIdempotent   bool            `gorm:"not null;default:false"`
	ErrorCode      string          `gorm:"type:varchar(64)"`
	ErrorMessage   string          `gorm:"type:varchar(255)"`
	CreatedAt      time.Time       `gorm:"not null"`
	UpdatedAt      time.Time       `gorm:"not null"`
	StartedAt      *time.Time
	FinishedAt     *time.Time
	LeaseOwner     string     `gorm:"type:varchar(64);not null;default:'';index"`
	LeaseExpiresAt *time.Time `gorm:"index"`
}

func (Job) TableName() string { return "jobs" }

type OutboxEvent struct {
	ID              uint64          `gorm:"primaryKey;autoIncrement"`
	DepartmentID    string          `gorm:"type:varchar(36);not null;default:'00000000-0000-0000-0000-000000000001';index"`
	ProjectID       string          `gorm:"type:varchar(36);not null;default:'';index" json:"project_id"`
	EventID         string          `gorm:"type:varchar(36);not null;uniqueIndex"`
	AggregateID     string          `gorm:"type:varchar(36);not null;index"`
	Subject         string          `gorm:"type:varchar(128);not null;index"`
	Payload         json.RawMessage `gorm:"type:jsonb;not null"`
	PublishAttempts int             `gorm:"not null;default:0"`
	NextAttemptAt   time.Time       `gorm:"not null;index"`
	PublishedAt     *time.Time      `gorm:"index"`
	FailedAt        *time.Time      `gorm:"index"`
	LastError       string          `gorm:"type:text"`
	CreatedAt       time.Time       `gorm:"not null"`
}

func (OutboxEvent) TableName() string { return "outbox_events" }

type SchemaMigration struct {
	RowID     uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"row_id"`
	Version   string    `gorm:"type:varchar(32);not null;uniqueIndex:ux_schema_migration_identity"`
	AppliedAt time.Time `gorm:"not null"`
}

func (SchemaMigration) TableName() string { return "schema_migrations" }
