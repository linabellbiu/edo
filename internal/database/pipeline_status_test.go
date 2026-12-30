package database

import (
	"context"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/model"
)

type narrowPipelineStatus struct {
	Status string `gorm:"type:varchar(16);not null;index"`
}

func (narrowPipelineStatus) TableName() string { return "pipeline_runs" }

func TestPostgresPipelineStatusUpgrade(t *testing.T) {
	db, err := Open(context.Background(), emptyPostgresConfig(t), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	exercisePipelineStatusUpgrade(t, db)
}

func exercisePipelineStatusUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	repo := model.GitRepository{ID: uuid.NewString(), Name: "状态字段验收仓库", IsActive: true}
	app := model.Application{ID: uuid.NewString(), Name: "status-upgrade", RepositoryID: repo.ID, IsActive: true}
	if err := db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&app).Error; err != nil {
		t.Fatal(err)
	}
	run := model.PipelineRun{ID: uuid.NewString(), ApplicationID: app.ID, Status: model.PipelineRunSucceeded,
		CommitSHA: "frozen-commit", WorkflowSnapshot: `{"frozen":true}`}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	defer db.Delete(&repo)
	defer db.Delete(&app)
	defer db.Delete(&run)
	// 旧版状态列早于队列通知。只在测试库还原这两步的升级顺序，不能在新触发器上直接缩窄列。
	const queueVersion = "202612300101"
	if err := db.Transaction(func(tx *gorm.DB) error {
		// 仅撤销测试库中该次迁移创建的通知和到期索引，正式迁移会重新安装它们。
		if err := tx.Exec("DROP FUNCTION edo_wake_queue() CASCADE").Error; err != nil {
			return err
		}
		if err := tx.Exec("DROP INDEX idx_edo_domain_due, idx_edo_certificate_due").Error; err != nil {
			return err
		}
		if err := tx.Migrator().AlterColumn(&narrowPipelineStatus{}, "Status"); err != nil {
			return err
		}
		return tx.Where("version IN ?", []string{"202610240072", queueVersion}).Delete(&model.SchemaMigration{}).Error
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Migrate(context.Background(), db); err != nil {
			t.Fatal(err)
		}
	}
	if err := VerifyMigrations(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var installed int
	if err := db.Raw(`SELECT count(*) FROM pg_trigger WHERE tgrelid = 'pipeline_runs'::regclass
		AND tgfoid = 'edo_wake_queue()'::regprocedure AND tgenabled = 'O'
		AND tgname IN ('edo_workflow_update','edo_workflow_delete','edo_release_run','edo_check_status')`).Scan(&installed).Error; err != nil || installed != 4 {
		t.Fatalf("升级后流水线状态通知不完整: %d, %v", installed, err)
	}
	statuses := []model.PipelineRunStatus{model.PipelineRunDetected, model.PipelineRunReady,
		model.PipelineRunBlocked, model.PipelineRunAwaitingApproval, model.PipelineRunRunning,
		model.PipelineRunSucceeded, model.PipelineRunFailed, model.PipelineRunSkipped, model.PipelineRunCanceled}
	for _, status := range statuses {
		if err := db.Model(&model.PipelineRun{}).Where("uuid = ?", run.ID).Update("status", status).Error; err != nil {
			t.Fatalf("状态 %s 无法写入升级后的字段: %v", status, err)
		}
		var stored model.PipelineRun
		if err := db.First(&stored, "uuid = ?", run.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != status || stored.ID != run.ID || stored.RowID != run.RowID ||
			stored.ApplicationID != app.ID || stored.CommitSHA != run.CommitSHA || stored.WorkflowSnapshot != run.WorkflowSnapshot {
			t.Fatalf("状态字段升级改变运行数据: status=%s run=%+v", status, stored)
		}
	}
}
