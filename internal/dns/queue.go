package dnsmanager

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"edo/internal/database"
)

// 调度只取空闲槽位能接收的任务和最近到期时间。执行仍由各自的数据库租约保护。
func (c *Controller) runScheduled(ctx context.Context, wake database.QueueSignal, record any, operation string, limit int, process func(context.Context, string) error) error {
	var workers sync.WaitGroup
	running := make(map[string]struct{}, limit)
	completed := make(chan string, limit)
	wake.Run(ctx, func() (time.Time, error) {
		for len(completed) > 0 {
			delete(running, <-completed)
		}
		free := limit - len(running)
		if free == 0 {
			return time.Time{}, nil
		}
		query := c.db.WithContext(ctx).Model(record).
			Select("uuid, GREATEST(next_attempt, claim_until) AS due").
			Where("next_attempt IS NOT NULL")
		if len(running) > 0 {
			// 处理协程可能尚未取得租约，避免重复派发同一行。
			query = query.Where("uuid NOT IN ?", slices.Collect(maps.Keys(running)))
		}
		var tasks []struct {
			UUID string
			Due  time.Time
		}
		if err := query.Order("due, id").Limit(free).Find(&tasks).Error; err != nil {
			slog.ErrorContext(ctx, "读取域名任务计划失败", "operation", operation, "err", err)
			return time.Time{}, err
		}
		for _, task := range tasks {
			if task.Due.After(time.Now()) {
				return task.Due, nil
			}
			running[task.UUID] = struct{}{}
			workers.Go(func() {
				if err := process(ctx, task.UUID); err != nil && ctx.Err() == nil {
					slog.ErrorContext(ctx, "处理域名任务失败", "operation", operation, "id", task.UUID, "err", err)
					// 领取或写回本身失败时，数据库可能仍显示立即到期。
					select {
					case <-ctx.Done():
					case <-time.After(5 * time.Second):
					}
				}
				completed <- task.UUID
				wake.Wake()
			})
		}
		return time.Time{}, nil
	})
	workers.Wait()
	return nil
}
