package database

import (
	"testing"

	"edo/internal/model"
	"github.com/google/uuid"
)

func TestInfrastructureAssignmentUpgradeKeepsOldHostGrantLocal(t *testing.T) {
	db := openGlobalDefaultProjectDatabase(t)
	grant := model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: uuid.NewString(), HostID: uuid.NewString()}
	if err := db.Create(&grant).Error; err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"SourceDepartmentID", "TargetDepartmentID"} {
		if err := db.Migrator().DropColumn(&grant, column); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("version = ?", "202612220097").Delete(&model.SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMigrations(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var after model.ProjectInfrastructureHostGrant
	if err := db.First(&after, "uuid = ?", grant.ID).Error; err != nil || after != grant {
		t.Fatalf("升级改变了已有主机授权: %+v %v", after, err)
	}
}
