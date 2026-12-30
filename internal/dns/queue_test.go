package dnsmanager

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestDomainQueuesWakeOnChangesAndLeaseExpiry(t *testing.T) {
	t.Setenv("EDO_TEST_POSTGRES_TEMPLATE", "")
	f, user, _ := certificateFixture(t)
	f.deploy(t, model.DeploymentPlanDocker, 8080)
	var reads atomic.Int32
	mustDomain(t, f.db.Callback().Query().After("gorm:query").Register("dns:test_queue", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "GREATEST(next_attempt, claim_until)") {
			reads.Add(1)
		}
	}))
	cfg := testutil.DatabaseConfig(t, f.db)
	queues := database.NewQueueEvents()
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() {
		if err := queues.Listen(ctx, cfg.DSN, slog.Default()); err != nil {
			t.Error(err)
		}
	})
	workers.Go(func() { _ = f.Run(ctx, queues.Domains) })
	workers.Go(func() { _ = f.RunCertificates(ctx, queues.Certificates) })
	defer func() { cancel(); workers.Wait() }()
	await := func(name string, check func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !check() {
			if time.Now().After(deadline) {
				t.Fatalf("%s 未按期执行", name)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	await("启动补查", func() bool { return reads.Load() == 2 })
	time.Sleep(5100 * time.Millisecond)
	if n := reads.Load(); n != 2 {
		t.Fatalf("无待处理域名和证书时仍在轮询，查询 %d 次", n)
	}
	f.register(t)
	await("申请域名", func() bool { return f.binding(t).Status == "active" })
	f.change(t, f.binding(t), true)
	await("释放域名", func() bool { return f.binding(t).ID == "" })
	id, err := f.SaveCertificate(f.ctx, f.domain.ID, user, CertificateInput{Prefix: "*", Email: "ops@example.com", AcceptTerms: true})
	mustDomain(t, err)
	readCert := func() model.DomainCertificate {
		var stored model.DomainCertificate
		mustDomain(t, f.db.Take(&stored, "uuid = ?", id).Error)
		return stored
	}
	await("首次签发", func() bool { return readCert().Status == "ready" })
	first := readCert()
	lease := time.Now().UTC().Add(800 * time.Millisecond)
	mustDomain(t, f.db.Model(&first).Updates(map[string]any{
		"renew_at": time.Now().Add(-time.Minute), "next_attempt": time.Now().Add(-time.Second),
		"claim": "interrupted", "claim_until": lease,
	}).Error)
	time.Sleep(150 * time.Millisecond)
	if readCert().Claim != "interrupted" {
		t.Fatal("租约尚未到期就重复领取证书")
	}
	await("租约到期续签", func() bool {
		next := readCert()
		return next.Claim == "" && next.Status == "ready" && next.CertificateRevision != first.CertificateRevision
	})
}
