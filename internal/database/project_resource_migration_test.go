package database

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"edo/internal/config"
	"edo/internal/model"
)

func TestProjectResourceAssociationMigrationPreservesExistingOwnership(t *testing.T) {
	db, err := Open(t.Context(), config.Database{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "resource-association-upgrade.db"), MaxOpenConns: 1, MaxIdleConns: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)
	if err := db.AutoMigrate(&assignmentLegacyApplication{}); err != nil {
		t.Fatal(err)
	}
	app := assignmentLegacyApplication{ID: "legacy-application", ProjectID: "default-owner-project", DepartmentID: "owner-department", UpdatedAt: time.Now().UTC()}
	if err := db.Create(&app).Error; err != nil {
		t.Fatal(err)
	}
	found := false
	for _, migration := range migrations {
		if migration.version == "202611260086" {
			found = true
			for range 2 {
				if err := migration.up(db); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if !found {
		t.Fatal("项目资源关联迁移未登记")
	}
	var stored assignmentLegacyApplication
	if err := db.First(&stored, "uuid = ?", app.ID).Error; err != nil || stored.ProjectID != app.ProjectID || stored.DepartmentID != app.DepartmentID || !stored.UpdatedAt.Equal(app.UpdatedAt) {
		t.Fatalf("升级改变已有资源: %+v %v", stored, err)
	}
	var count int64
	if err := db.Model(&model.ProjectResourceExclusion{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("升级不能自动移除既有项目资源: %d %v", count, err)
	}
}
