package outbox

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestOutboxQueueSleepsUntilRetryOrCommit(t *testing.T) {
	db := testutil.NewDatabase(t)
	queues := database.NewQueueEvents()
	sent := make(chan string, 2)
	p := newBatchTestPublisher(db, batchPublisherFunc(func(_ context.Context, _ string, _ []byte, id string) error {
		sent <- id
		return nil
	}))
	var reads atomic.Int32
	if err := db.Callback().Query().After("gorm:query").Register("outbox:test_count", func(tx *gorm.DB) {
		if tx.Statement.Table == "outbox_events" {
			reads.Add(1)
		}
	}); err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(2 * time.Second)
	event := model.OutboxEvent{EventID: "later", Subject: "edo.test", Payload: []byte("{}"), NextAttemptAt: due}
	if err := db.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 2)
	cfg := testutil.DatabaseConfig(t, db)
	go func() { done <- queues.Listen(ctx, cfg.DSN, p.logger) }()
	go func() { done <- p.Run(ctx, queues.Outbox) }()
	defer func() { cancel(); <-done; <-done }()
	deadline := time.Now().Add(time.Second)
	for reads.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(650 * time.Millisecond)
	if got := reads.Load(); got != 2 {
		t.Fatalf("等待重试时只应查询一次到期消息和一次截止时间，实际 %d 次", got)
	}
	event.ID, event.EventID, event.NextAttemptAt = 0, "now", time.Now()
	if err := db.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"now", "later"} {
		select {
		case got := <-sent:
			if got != want || got == "later" && time.Now().Before(due.Truncate(time.Microsecond)) {
				t.Fatalf("投递顺序或重试时间错误: %s，期望 %s", got, want)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("未收到消息 %s", want)
		}
	}
}
