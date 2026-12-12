package worker

import (
	"context"
	"edo/internal/task"
	"testing"
	"time"
)

func TestDispatchFairnessAndBoundedWait(t *testing.T) {
	build := &fakeQueueMessage{subject: "build"}
	notify := &fakeQueueMessage{subject: "notify"}
	queue := []pendingTask{{message: build}, {message: build}, {message: notify}}
	if nextPending(queue, map[string]int{"build": 1}, "", 4) != 2 {
		t.Fatal("构建占用时没有让其他类型先运行")
	}
	if nextPending(queue, nil, "build", 4) != 2 {
		t.Fatal("串行任务应轮换处理")
	}
	if nextPending(queue, nil, "notify", 4) != 0 {
		t.Fatal("同类任务改变了先后顺序")
	}
	queue[0].skipped = 4
	if nextPending(queue, map[string]int{"build": 1}, "build", 4) != 0 {
		t.Fatal("未限制队首等待")
	}
}

func TestWaitingTaskRenewsWithoutPrematureClaim(t *testing.T) {
	db := openWorkerTestDB(t, "waiting_heartbeat")
	registry := NewRegistry()
	started := make(chan string, 3)
	release := make(chan struct{})
	for _, kind := range []string{"pipeline.build", "notification.dispatch"} {
		if err := registry.Register(kind, func(ctx context.Context, m task.Message) error {
			started <- m.Kind
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	w := newTestWorker(db, registry)
	w.ackPeriod = 10 * time.Millisecond
	input := make(chan queueMessage)
	_, first := createWorkerTestJob(t, db, "pipeline.build", 1)
	_, second := createWorkerTestJob(t, db, "pipeline.build", 1)
	_, third := createWorkerTestJob(t, db, "notification.dispatch", 1)
	second.subject = "edo.task.pipeline.build"
	first.subject = second.subject
	third.subject = "edo.task.notification.dispatch"
	next := &heartbeatQueueMessage{fakeQueueMessage: second}
	done := w.startProcessors(t.Context(), input)
	input <- first
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("首个任务未运行")
	}
	input <- next
	input <- third
	close(input)
	deadline := time.Now().Add(time.Second)
	for next.progress.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	stats := w.RuntimeStats()
	close(release)
	if stats.Active != 1 || stats.Executed != 1 || stats.Waiting != 2 || next.progress.Load() < 2 {
		t.Fatalf("排队期间的租约或心跳不正确: %+v", stats)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("没有排空任务")
	}
	if <-started != "notification.dispatch" || <-started != "pipeline.build" {
		t.Fatal("未按任务类型轮换")
	}
	if !first.acked || !second.acked || !third.acked || next.naked || w.RuntimeStats().Waiting != 0 {
		t.Fatal("等待后重复投递或任务未完成")
	}
}
