package k3s

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestInstallationQueueWakesAtLeaseExpiry(t *testing.T) {
	f := newFixture(t)
	plan, err := f.service.Preview(f.ctx, f.actor.ID, f.input())
	if err != nil {
		t.Fatal(err)
	}
	queues := database.NewQueueEvents()
	cfg := testutil.DatabaseConfig(t, f.db)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() { _ = f.service.Run(ctx, queues) })
	workers.Go(func() { _ = queues.Listen(ctx, cfg.DSN, slog.Default()) })
	defer func() { cancel(); workers.Wait() }()
	select {
	case <-queues.Outbox:
	case <-time.After(5 * time.Second):
		t.Fatal("安装队列未启动")
	}
	expiry := time.Now().UTC().Add(500 * time.Millisecond)
	if err := f.db.Model(&model.K3sInstallation{}).Where("uuid = ?", plan.ID).
		Updates(map[string]any{"status": "running", "lease_expires_at": expiry}).Error; err != nil {
		t.Fatal(err)
	}
	for {
		var row model.K3sInstallation
		if err := f.db.First(&row, "uuid = ?", plan.ID).Error; err != nil {
			t.Fatal(err)
		}
		if row.Status == "failed" {
			if row.FinishedAt == nil || row.FinishedAt.Before(expiry.Truncate(time.Microsecond)) || row.LeaseExpiresAt != nil {
				t.Fatal("安装租约恢复过早或未释放")
			}
			return
		}
		if time.Now().After(expiry.Add(3 * time.Second)) {
			t.Fatal("安装租约到期后没有自动恢复")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
