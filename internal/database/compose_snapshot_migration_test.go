package database

import (
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/model"
)

func TestComposeSnapshotUpgrade(t *testing.T) {
	exerciseComposeSnapshotUpgrade(t, openGlobalDefaultProjectDatabase(t))
}

func exerciseComposeSnapshotUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	history := model.DeploymentRecord{ID: uuid.NewString(), ComposeYAML: "services: {}", Status: model.DeploymentSucceeded}
	must(db.Create(&history).Error)
	defer func() { must(db.Delete(&history).Error) }()
	must(db.Migrator().DropColumn(&model.DeploymentRecord{}, "ComposeRollbackSnapshot"))
	must(db.Where("version = ?", "202612190096").Delete(&model.SchemaMigration{}).Error)
	must(Migrate(t.Context(), db))
	must(VerifyMigrations(t.Context(), db))
	var stored model.DeploymentRecord
	must(db.Select("compose_yaml", "compose_rollback_snapshot", "status").Where("uuid = ?", history.ID).Take(&stored).Error)
	if stored.ComposeRollbackSnapshot != "" || stored.ComposeYAML != history.ComposeYAML || stored.Status != history.Status {
		t.Fatal("历史部署升级后必须保留原内容与状态，不能推测原镜像身份")
	}
}
