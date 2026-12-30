package database

import (
	"log/slog"
	"testing"
	"time"

	"edo/internal/model"
)

func TestQueueMigrationPreservesPendingWorkOnUpgrade(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, emptyPostgresConfig(t), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)
	// 暂缓这一版迁移，在旧结构中先留下待投递消息，再通过实际升级入口安装通知。
	const version = "202612300101"
	if err := db.AutoMigrate(&model.SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.SchemaMigration{Version: version, AppliedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	pending := model.OutboxEvent{EventID: "pending-upgrade", Subject: "edo.test", Payload: []byte("{}"), NextAttemptAt: time.Now().UTC().Truncate(time.Microsecond)}
	if err := db.Create(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("version = ?", version).Delete(&model.SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if err := VerifyMigrations(ctx, db); err != nil {
		t.Fatal(err)
	}
	var installed bool
	if err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'edo_repository_rule' AND tgrelid = 'release_workflows'::regclass)").Scan(&installed).Error; err != nil || !installed {
		t.Fatalf("升级未安装规则通知: %v", err)
	}
	var stored model.OutboxEvent
	if err := db.First(&stored, pending.ID).Error; err != nil || stored.EventID != pending.EventID || stored.PublishedAt != nil || !stored.NextAttemptAt.Equal(pending.NextAttemptAt) {
		t.Fatalf("升级改写了待投递消息: %+v, %v", stored, err)
	}
}
