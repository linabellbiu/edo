package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"edo/internal/config"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/task"
)

type MessagePublisher interface {
	Publish(ctx context.Context, subject string, payload []byte, messageID string) error
}

// TerminalFailureResolver 在任务永久无法进入队列时，把关联的业务状态收敛为失败。
// 实现与 Worker 执行失败时使用的终止钩子相同，保证两条失败路径的收敛结果一致。
type TerminalFailureResolver interface {
	ResolveTerminalFailure(ctx context.Context, tx *gorm.DB, job model.Job, code, message string) error
}

const (
	maximumPublishBatchSize = 100
	payloadBatchSize        = 10
	queuePublishErrorCode   = "queue_publish_failed"
	queuePublishErrorText   = "任务进入队列失败，请稍后重试"
)

type Publisher struct {
	db            *gorm.DB
	messages      MessagePublisher
	logger        *slog.Logger
	maxAttempts   int
	subjectPrefix string
	deadSubject   string
	failures      TerminalFailureResolver
}

func New(db *gorm.DB, messages MessagePublisher, logger *slog.Logger, natsConfig config.NATS) *Publisher {
	return &Publisher{
		db: db, messages: messages, logger: logger,
		maxAttempts:   natsConfig.MaxAttempts,
		subjectPrefix: natsConfig.SubjectPrefix, deadSubject: natsConfig.DeadSubject,
	}
}

// ConfigureTerminalFailures 注册业务收敛器。未注册时，投递耗尽只更新 Job，不会推进业务状态，
// 因此生产装配必须调用此方法。
func (p *Publisher) ConfigureTerminalFailures(resolver TerminalFailureResolver) {
	p.failures = resolver
}

func (p *Publisher) Run(ctx context.Context, wake database.QueueSignal) error {
	wake.Run(ctx, func() (time.Time, error) {
		if err := p.PublishBatch(ctx, maximumPublishBatchSize); err != nil {
			p.logger.Error("投递 Outbox 消息失败", "operation", "outbox_publish_batch", "err", err)
			return time.Time{}, err
		}
		// 本轮失败的消息已保存重试时间。批次之外还有到期消息时立即继续。
		var next []time.Time
		if err := p.db.WithContext(ctx).Model(&model.OutboxEvent{}).
			Where("published_at IS NULL AND failed_at IS NULL").
			Order("next_attempt_at").Limit(1).Pluck("next_attempt_at", &next).Error; err != nil {
			p.logger.ErrorContext(ctx, "读取消息重试时间失败", "operation", "outbox_schedule", "err", err)
			return time.Time{}, err
		}
		if len(next) == 0 {
			return time.Time{}, nil
		}
		return next[0], nil
	})
	return nil
}

func (p *Publisher) PublishBatch(ctx context.Context, limit int) error {
	if limit <= 0 {
		return nil
	}
	limit = min(limit, maximumPublishBatchSize)
	var ids []uint64
	now := time.Now().UTC()
	if err := p.db.WithContext(ctx).Model(&model.OutboxEvent{}).
		Where("published_at IS NULL AND failed_at IS NULL AND next_attempt_at <= ?", now).
		Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("读取待投递消息失败: %w", err)
	}
	// 先固定本轮 ID，再小批读取大字段；失败、退避及新插入事件都不会改写本轮集合。
	var events []model.OutboxEvent
	var persistErr error
	for offset := 0; offset < len(ids); offset += payloadBatchSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch := ids[offset:min(offset+payloadBatchSize, len(ids))]
		if err := p.db.WithContext(ctx).Omit("last_error").
			Where("id IN ? AND published_at IS NULL AND failed_at IS NULL AND next_attempt_at <= ?", batch, now).Order("id ASC").Find(&events).Error; err != nil {
			return fmt.Errorf("读取待投递消息失败: %w", err)
		}
		for i := range events {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := p.publishOne(ctx, &events[i]); err != nil {
				persistErr = err
				p.logger.Error("投递 Outbox 消息失败",
					"operation", "outbox_publish",
					"event_id", events[i].EventID,
					"aggregate_id", events[i].AggregateID,
					"attempt", events[i].PublishAttempts+1,
					"err", err,
				)
			}
			// 不等整轮发布结束就解除已处理载荷的引用。
			events[i] = model.OutboxEvent{}
		}
	}
	return persistErr
}

func (p *Publisher) publishOne(ctx context.Context, event *model.OutboxEvent) error {
	subject, err := p.transportSubject(event)
	if err == nil {
		err = p.messages.Publish(ctx, subject, event.Payload, event.EventID)
	}
	now := time.Now().UTC()
	if err == nil {
		return p.db.WithContext(ctx).Model(event).Updates(map[string]any{
			"published_at": now,
			"last_error":   "",
		}).Error
	}

	attempts := event.PublishAttempts + 1
	updates := map[string]any{
		"publish_attempts": attempts,
		"last_error":       err.Error(),
		"next_attempt_at":  now.Add(retryDelay(attempts)),
	}
	if attempts >= p.maxAttempts {
		updates["failed_at"] = now
	}
	if updateErr := p.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if updateErr := tx.Model(event).Updates(updates).Error; updateErr != nil {
			return updateErr
		}
		if attempts < p.maxAttempts {
			return nil
		}
		return p.terminateJob(ctx, tx, event.AggregateID, now)
	}); updateErr != nil {
		return fmt.Errorf("记录消息投递失败状态时发生错误: %v；原始错误: %w", updateErr, err)
	}
	p.logger.ErrorContext(ctx, "投递 Outbox 消息失败", "operation", "outbox_publish",
		"event_id", event.EventID, "aggregate_id", event.AggregateID, "attempt", attempts, "err", err)
	return nil
}

// terminateJob 把仍处于待投递状态的任务收敛为失败，并调用业务收敛器更新关联的流水线运行或发布记录。
// 条件更新保证只有一个路径能完成收敛；已被其他路径推进的任务直接跳过。
func (p *Publisher) terminateJob(ctx context.Context, tx *gorm.DB, jobID string, now time.Time) error {
	var job model.Job
	err := tx.First(&job, "uuid = ? AND status = ?", jobID, model.JobPending).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取待收敛任务失败: %w", err)
	}
	result := tx.Model(&model.Job{}).
		Where("uuid = ? AND status = ?", jobID, model.JobPending).
		Updates(map[string]any{
			"status":        model.JobFailed,
			"error_code":    queuePublishErrorCode,
			"error_message": queuePublishErrorText,
			"finished_at":   now,
			"updated_at":    now,
		})
	if result.Error != nil {
		return fmt.Errorf("收敛任务状态失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return nil
	}
	if p.failures == nil {
		return nil
	}
	if err := p.failures.ResolveTerminalFailure(ctx, tx, job, queuePublishErrorCode, queuePublishErrorText); err != nil {
		return fmt.Errorf("更新关联业务状态失败: %w", err)
	}
	return nil
}

func (p *Publisher) transportSubject(event *model.OutboxEvent) (string, error) {
	if event.Subject == p.deadSubject || !strings.HasPrefix(event.Subject, task.LogicalSubjectPrefix+".") {
		return event.Subject, nil
	}
	var message task.Message
	if err := json.Unmarshal(event.Payload, &message); err != nil {
		return "", fmt.Errorf("解析任务消息封套失败: %w", err)
	}
	if message.Version != 1 || message.JobID == "" || message.JobID != event.AggregateID ||
		message.MaxAttempts < 1 || message.Payload == nil {
		return "", errors.New("任务消息封套与 Outbox 记录不一致")
	}
	return task.TransportSubject(event.Subject, message.Kind, p.subjectPrefix)
}

func retryDelay(attempt int) time.Duration {
	delays := []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute}
	if attempt <= 0 {
		return delays[0]
	}
	if attempt > len(delays) {
		return delays[len(delays)-1]
	}
	return delays[attempt-1]
}
