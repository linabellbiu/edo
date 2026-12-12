package worker

import (
	"context"
	"slices"
	"time"
)

// 满载时只延长传输层确认期限，不预占数据库租约，也不消耗业务重试。
func (w *Worker) enqueue(ctx context.Context, input chan<- queueMessage, message queueMessage) {
	select {
	case input <- message:
		return
	default:
	}
	tick := time.NewTicker(w.ackPeriod)
	defer tick.Stop()
	for {
		select {
		case input <- message:
			return
		case <-ctx.Done():
			w.nak(message, 5*time.Second, "shutdown")
			return
		case <-tick.C:
			w.ackProgress(message, "")
		}
	}
}

type pendingTask struct {
	message queueMessage
	skipped int
}

// 同类任务按到达顺序派发。优先补充占用槽位较少的任务类型，限制队首被超越的次数。
func nextPending(queue []pendingTask, running map[string]int, last string, limit int) int {
	if queue[0].skipped >= limit {
		return 0
	}
	best := 0
	for i := 1; i < len(queue); i++ {
		a, b := queue[i].message.Subject(), queue[best].message.Subject()
		if running[a] < running[b] || running[a] == running[b] && b == last && a != last {
			best = i
		}
	}
	return best
}

func (w *Worker) startProcessors(ctx context.Context, input <-chan queueMessage) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		capacity := w.config.Concurrency
		limit := min(32, capacity*2)
		queue := make([]pendingTask, 0, limit)
		finished := make(chan string, capacity)
		running := make(map[string]int)
		tick := time.NewTicker(w.ackPeriod)
		defer tick.Stop()
		defer w.waiting.Store(0)
		active, last := 0, ""
		for input != nil || len(queue) > 0 || active > 0 {
			if ctx.Err() != nil {
				for _, task := range queue {
					w.nak(task.message, 5*time.Second, "shutdown")
				}
				for range active {
					<-finished
				}
				return
			}
			if active < capacity && len(queue) > 0 {
				index := nextPending(queue, running, last, limit)
				message := queue[index].message
				if index > 0 {
					queue[0].skipped++
				}
				queue = slices.Delete(queue, index, index+1)
				w.waiting.Store(int64(len(queue)))
				active++
				last = message.Subject()
				running[last]++
				go func() {
					defer func() { finished <- message.Subject() }()
					w.process(ctx, message)
				}()
				continue
			}
			source := input
			if len(queue) == limit {
				source = nil
			}
			select {
			case <-ctx.Done():
				continue
			case message, ok := <-source:
				if !ok {
					input = nil
					continue
				}
				queue = append(queue, pendingTask{message: message})
				w.waiting.Store(int64(len(queue)))
			case subject := <-finished:
				active--
				running[subject]--
				if running[subject] == 0 {
					delete(running, subject)
				}
			case <-tick.C:
				for _, task := range queue {
					w.ackProgress(task.message, "")
				}
			}
		}
	}()
	return done
}
