package database_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestQueueNotificationsCommitRollbackAndReconnect(t *testing.T) {
	t.Setenv("EDO_TEST_POSTGRES_TEMPLATE", "")
	db := testutil.NewDatabase(t)
	cfg := testutil.DatabaseConfig(t, db)
	queues := database.NewQueueEvents()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- queues.Listen(ctx, cfg.DSN, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	defer func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("取消后通知连接未停止")
		}
	}()
	expect := func(signal database.QueueSignal) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(5 * time.Second):
			t.Fatal("没有收到队列唤醒")
		}
	}
	all := func() {
		for _, signal := range []database.QueueSignal{
			queues.Outbox, queues.Workflows, queues.Releases, queues.Installations, queues.Leases,
			queues.Repositories, queues.RepositoryChecks, queues.Domains, queues.Certificates,
			queues.KubeDirectory, queues.KubeInventory, queues.HostBandwidth,
		} {
			expect(signal)
		}
	}
	all()
	event := model.OutboxEvent{EventID: "committed", Subject: "edo.test", Payload: []byte("{}"), NextAttemptAt: time.Now()}
	tx := db.Begin()
	if err := tx.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	event.ID = 0
	tx = db.Begin()
	if err := tx.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	select {
	case <-queues.Outbox:
		t.Fatal("回滚或未提交事务产生了通知")
	case <-time.After(150 * time.Millisecond):
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	expect(queues.Outbox)
	cluster := model.KubernetesCluster{ID: "queue-test-cluster", Name: "queue-test", ProjectID: database.GlobalDefaultProjectID()}
	if err := db.Create(&cluster).Error; err != nil {
		t.Fatal(err)
	}
	expect(queues.KubeDirectory)
	expect(queues.KubeInventory)
	if err := db.Model(&cluster).Update("updated_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	select {
	case <-queues.KubeDirectory:
		t.Fatal("仅更新时间不应重新发现集群")
	case <-time.After(150 * time.Millisecond):
	}
	if err := db.Model(&cluster).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	expect(queues.KubeDirectory)
	expect(queues.KubeInventory)
	project := model.Project{ID: "queue-test-project", DepartmentID: database.DefaultDepartmentID, Name: "queue-test", IsActive: true}
	if err := db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	expect(queues.KubeDirectory)
	expect(queues.KubeInventory)
	if err := db.Model(&project).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	expect(queues.KubeDirectory)
	expect(queues.KubeInventory)

	// 仅在本用例的临时库断开本次专用监听会话，重连后即使没有新提交也要补查。
	var terminated bool
	if err := db.Raw("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname=current_database() AND query='LISTEN edo_queue'").Scan(&terminated).Error; err != nil || !terminated {
		t.Fatalf("未断开本次测试的通知连接: %v", err)
	}
	all()
}

func TestQueueSignalRetainsChangesDuringProcessing(t *testing.T) {
	queue := database.NewQueueEvents().Workflows
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rounds := make(chan int, 3)
	done := make(chan struct{})
	go func() {
		defer close(done)
		n := 0
		queue.Run(ctx, func() (time.Time, error) {
			n++
			if n == 1 {
				for range 100 {
					queue.Wake()
				}
			}
			rounds <- n
			return time.Time{}, nil
		})
	}()
	queue.Wake()
	for range 2 {
		select {
		case <-rounds:
		case <-time.After(time.Second):
			t.Fatal("队列处理期间的新提交被遗漏")
		}
	}
	select {
	case <-rounds:
		t.Fatal("同批通知没有合并")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	<-done
}
