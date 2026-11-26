package database

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"edo/internal/config"
	"edo/internal/model"
)

type assignmentLegacyApplication struct {
	RowID        uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	ID           string `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ProjectID    string
	DepartmentID string
	UpdatedAt    time.Time
}

func (assignmentLegacyApplication) TableName() string { return "applications" }

type assignmentLegacyRun struct {
	RowID         uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	ID            string `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	ApplicationID string
	ProjectID     string
	DepartmentID  string
	Status        string
}

func (assignmentLegacyRun) TableName() string { return "pipeline_runs" }

func TestApplicationAssignmentMigrationPreservesOwnersAndHistory(t *testing.T) {
	db, err := Open(t.Context(), config.Database{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "assignment-upgrade.db"), MaxOpenConns: 1, MaxIdleConns: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)
	if err := db.AutoMigrate(&assignmentLegacyApplication{}, &assignmentLegacyRun{}); err != nil {
		t.Fatal(err)
	}
	app := assignmentLegacyApplication{ID: "legacy-application", ProjectID: "owner-project", DepartmentID: "owner-department", UpdatedAt: time.Now().UTC()}
	run := assignmentLegacyRun{ID: "legacy-run", ApplicationID: app.ID, ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, Status: "running"}
	if err := db.Create(&app).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	found := false
	for _, migration := range migrations {
		if migration.version == "202611260085" {
			found = true
			for range 2 {
				if err := migration.up(db); err != nil {
					t.Fatalf("旧表应用分配迁移失败：%v", err)
				}
			}
		}
	}
	if !found {
		t.Fatal("应用分配迁移未登记")
	}
	var storedApp struct {
		ProjectID, DepartmentID string
		AssignmentRevision      uint64
		UpdatedAt               time.Time
	}
	if err := db.Table("applications").Select("project_id", "department_id", "assignment_revision", "updated_at").Where("uuid = ?", app.ID).Take(&storedApp).Error; err != nil || storedApp.ProjectID != app.ProjectID || storedApp.DepartmentID != app.DepartmentID || storedApp.AssignmentRevision != 0 || !storedApp.UpdatedAt.Equal(app.UpdatedAt) {
		t.Fatalf("迁移改变了已有应用归属或配置时间：%+v err=%v", storedApp, err)
	}
	var storedRun struct{ ProjectID, DepartmentID, Status, AccessProjectID, ApplicationProjectAssignmentID string }
	if err := db.Table("pipeline_runs").Select("project_id", "department_id", "status", "access_project_id", "application_project_assignment_id").Where("uuid = ?", run.ID).Take(&storedRun).Error; err != nil || storedRun.ProjectID != run.ProjectID || storedRun.DepartmentID != run.DepartmentID || storedRun.Status != run.Status || storedRun.AccessProjectID != "" || storedRun.ApplicationProjectAssignmentID != "" {
		t.Fatalf("迁移改变了历史运行或伪造新授权：%+v err=%v", storedRun, err)
	}
	var count int64
	if err := db.Model(&model.ApplicationProjectAssignment{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("升级不应给旧应用自动授予额外项目：%d %v", count, err)
	}
}
