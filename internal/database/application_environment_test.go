package database

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"edo/internal/config"
	"edo/internal/model"
)

func TestApplicationEnvironmentMigration(t *testing.T) {
	dsn := migrationPostgresDSN(t)
	db, err := Open(context.Background(), config.Database{Driver: "postgres", DSN: dsn, MaxOpenConns: 2, MaxIdleConns: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	ctx := context.Background()
	if err = Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	old := model.DeliveryVariable{ID: uuid.NewString(), ScopeKey: uuid.NewString(), Name: "OLD", Kind: "env", Usage: "deploy", Version: 1, IsActive: true, ProtectedRefs: []string{}}
	if err = db.Create(&old).Error; err != nil || old.AutoDeploy {
		t.Fatal("初建或默认值不正确", err)
	}
	if err = db.Migrator().DropColumn(&model.DeliveryVariable{}, "AutoDeploy"); err != nil {
		t.Fatal(err)
	}
	if err = db.Where("version = ?", "202611050076").Delete(&model.SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err = Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var retained model.DeliveryVariable
	if err = db.First(&retained, "uuid = ?", old.ID).Error; err != nil || retained.RowID != old.RowID || retained.Name != old.Name || retained.AutoDeploy {
		t.Fatal("升级改写旧变量或自动启用旧配置", err)
	}
	next := model.DeliveryVariable{ID: uuid.NewString(), ScopeKey: uuid.NewString(), Name: "NEW", Kind: "env_text", Usage: "deploy", Version: 1, AutoDeploy: true, ProtectedRefs: []string{}}
	if err = db.Create(&next).Error; err != nil || next.RowID <= old.RowID {
		t.Fatal("升级后不能继续写入", err)
	}
	if err = Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = VerifyMigrations(ctx, db); err != nil {
		t.Fatal(err)
	}
}
