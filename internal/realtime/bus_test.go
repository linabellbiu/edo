package realtime

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"edo/internal/database"
	"edo/internal/model"
)

func TestBusRetainsScopeAfterRequestCanceled(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), DB: 2})
	defer client.Close()
	bus := New(nil, client, "edo-test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer bus.Close()
	subscription, err := bus.SubscribeState(context.Background(), "department-a", false)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()
	ctx, cancel := context.WithCancel(database.WithDepartmentScope(context.Background(), database.DepartmentScope{DepartmentID: "department-a"}))
	bus.Changed(ctx, "applications", "")
	cancel()
	select {
	case message := <-subscription.Channel():
		if message.Channel != "edo-test:db2:department:department-a" || message.Payload != "applications" {
			t.Fatalf("通知部门或数据库隔离不正确: %+v", message)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("请求结束后通知丢失")
	}
}

func TestNewPipelineRunOnlyInvalidatesItsOwnProjectList(t *testing.T) {
	f := newApplicationNotificationFixture(t)
	f.run.WorkflowID = "workflow"
	if err := f.db.WithContext(f.owner).Model(&f.run).Update("workflow_id", f.run.WorkflowID).Error; err != nil {
		t.Fatal(err)
	}
	subscription, err := f.bus.SubscribeProject(f.owner)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()
	wait := func() string {
		t.Helper()
		select {
		case message := <-subscription.Channel():
			return message.Payload
		case <-time.After(2 * time.Second):
			t.Fatal("未收到运行变更")
			return ""
		}
	}
	f.bus.PipelineRunCreated(f.owner, &f.run)
	got := map[string]bool{wait(): true, wait(): true}
	if !got["pipeline_run_list"] || !got[f.ownerChange("pipeline_runs").payload()] {
		t.Fatal("新运行应同时通知运行列表和对应应用、流水线", got)
	}
	f.bus.Changed(f.owner, "pipeline_runs", f.run.ID)
	if got := wait(); got != f.ownerChange("pipeline_runs").payload() {
		t.Fatal("运行状态更新不应使整个列表失效", got)
	}
	f.bus.publishChanged(f.owner, "applications", "")
	if got := wait(); got != "applications" {
		t.Fatal("运行状态更新附带了未预期的通知", got)
	}
}

func TestRealtimeInfrastructureAndWorkflowUseStableIDs(t *testing.T) {
	f := newApplicationNotificationFixture(t)
	sub, err := f.bus.SubscribeEvents(f.owner, &model.User{ID: "operator", DepartmentID: f.app.DepartmentID})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	for _, value := range []any{
		&model.Host{ID: "host", Name: "host"},
		&model.DockerEndpoint{ID: "endpoint", Name: "docker", HostID: "host"},
		&model.KubernetesCluster{ID: "cluster", Name: "cluster"},
		&model.ReleaseWorkflow{ID: "workflow", Name: "workflow", ApplicationID: f.app.ID},
	} {
		if err := f.db.WithContext(f.owner).Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []Change{
		{Resource: "hosts", ID: "host"}, {Resource: "host_resources", ID: "host"},
		{Resource: "docker_containers", ID: "endpoint"}, {Resource: "clusters", ID: "cluster"},
		{Resource: "workflows", ID: "workflow"}, {Resource: "hosts"}, {Resource: "clusters"},
	} {
		switch {
		case change.ID != "":
			f.bus.publishChanged(f.owner, change.Resource, change.ID)
		case change.Resource == "hosts":
			f.bus.HostListChanged(f.owner, f.app.DepartmentID)
		default:
			f.bus.Changed(f.owner, "cluster_list", f.app.DepartmentID)
		}
		select {
		case msg := <-sub.Channel():
			if msg == nil || msg.Payload != change.payload() {
				t.Fatalf("期望 %+v，收到 %+v", change, msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("缺少资源变更通知 %+v", change)
		}
	}
}

func TestBusEnqueueDoesNotBlockWhenPublisherIsUnavailable(t *testing.T) {
	// 模拟发送协程阻塞：没有消费者时仍必须保持有限缓冲和非阻塞入口。
	bus := &Bus{ctx: context.Background(), queue: make(chan change, 1), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for index := range 5000 {
			bus.LogsChanged(context.Background(), fmt.Sprint(index))
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("通知入口阻塞了业务调用")
	}
	if len(bus.queue) != 1 || bus.lastOverflow.Load() == 0 {
		t.Fatal("通知队列未保持容量或未记录过载")
	}
}
