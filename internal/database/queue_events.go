package database

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// QueueSignal 只提示有变化，消费者从数据库重新读取事实。处理期间的多个通知合并为下一轮。
type QueueSignal chan struct{}

func (q QueueSignal) Wake() {
	select {
	case q <- struct{}{}:
	default:
	}
}

// Run 只在提交、重连、任务截止或处理失败后运行。空队列返回零时间，不创建定时器。
func (q QueueSignal) Run(ctx context.Context, process func() (time.Time, error)) {
	q.RunScheduled(ctx, func(bool) (time.Time, error) { return process() })
}

// RunScheduled 区分配置变化和到期，定时处理已知任务时不必重读整张计划表。
func (q QueueSignal) RunScheduled(ctx context.Context, process func(changed bool) (time.Time, error)) {
	var alarm <-chan time.Time
	retry := time.Second
	for ctx.Err() == nil {
		changed := false
		select {
		case <-ctx.Done():
			return
		case <-q:
			changed = true
		case <-alarm:
		}
		if ctx.Err() != nil {
			return
		}
		next, err := process(changed)
		alarm = nil
		if err != nil {
			// 写入失败也可能伴随新的通知，限速期间保留一次唤醒，避免故障时空转。
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
			retry = min(retry*2, 30*time.Second)
			q.Wake()
			continue
		}
		retry = time.Second
		if !next.IsZero() {
			alarm = time.After(time.Until(next))
		}
	}
}

type QueueEvents struct {
	HostBandwidth                  QueueSignal
	Installations, Leases, Outbox  QueueSignal
	Workflows, Releases            QueueSignal
	Repositories, RepositoryChecks QueueSignal
	Domains, Certificates          QueueSignal
	KubeDirectory, KubeInventory   QueueSignal
}

func NewQueueEvents() *QueueEvents {
	return &QueueEvents{
		HostBandwidth: make(QueueSignal, 1),
		Installations: make(QueueSignal, 1), Leases: make(QueueSignal, 1),
		Outbox: make(QueueSignal, 1), Workflows: make(QueueSignal, 1), Releases: make(QueueSignal, 1),
		Repositories: make(QueueSignal, 1), RepositoryChecks: make(QueueSignal, 1),
		Domains: make(QueueSignal, 1), Certificates: make(QueueSignal, 1),
		KubeDirectory: make(QueueSignal, 1), KubeInventory: make(QueueSignal, 1),
	}
}

func (q *QueueEvents) WakeAll() {
	q.HostBandwidth.Wake()
	q.Installations.Wake()
	q.Leases.Wake()
	q.Outbox.Wake()
	q.Workflows.Wake()
	q.Releases.Wake()
	q.Repositories.Wake()
	q.RepositoryChecks.Wake()
	q.Domains.Wake()
	q.Certificates.Wake()
	q.KubeDirectory.Wake()
	q.KubeInventory.Wake()
}

// Listen 使用一条专用 pgx 会话。必须先完成 LISTEN 再补查，覆盖启动和重连时错过的提交。
func (q *QueueEvents) Listen(ctx context.Context, dsn string, logger *slog.Logger) error {
	cfg, _, err := postgresConnectionConfig(dsn)
	if err != nil {
		logConnectionFailure(ctx, logger, "queue_listener_config", "postgres", err)
		return errors.New("后台任务通知配置无效")
	}
	retry := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err = q.listen(ctx, cfg)
		if ctx.Err() != nil {
			return nil
		}
		logConnectionFailure(ctx, logger, "queue_listener", "postgres", err)
		if time.Since(start) >= time.Minute {
			retry = time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(retry):
			retry = min(retry*2, 30*time.Second)
		}
	}
	return nil
}

func (q *QueueEvents) listen(ctx context.Context, cfg *pgx.ConnConfig) error {
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(setup, cfg)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(setup, "LISTEN edo_queue"); err != nil {
		return err
	}
	cancel()
	q.WakeAll()
	for {
		event, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		switch event.Payload {
		case "host_bandwidth":
			q.HostBandwidth.Wake()
		case "install":
			q.Installations.Wake()
			q.Leases.Wake()
		case "lease":
			q.Leases.Wake()
		case "outbox":
			q.Outbox.Wake()
		case "workflow":
			q.Workflows.Wake()
		case "release":
			q.Releases.Wake()
		case "repository":
			q.Repositories.Wake()
		case "repository_check":
			q.RepositoryChecks.Wake()
		case "kube":
			q.KubeDirectory.Wake()
			q.KubeInventory.Wake()
		case "domain":
			q.Domains.Wake()
		case "certificate":
			q.Certificates.Wake()
		}
	}
}
