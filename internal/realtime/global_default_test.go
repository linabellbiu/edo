package realtime

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestGlobalDefaultAndAssignedProjectNotificationsKeepTheirDepartments(t *testing.T) {
	f := newApplicationNotificationFixture(t)
	target := f.targets[0]
	department := model.Department{ID: uuid.NewString(), Name: "接收应用的部门", IsActive: true}
	if err := f.db.Create(&department).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&target).Update("department_id", department.ID).Error; err != nil {
		t.Fatal(err)
	}
	subscribe := func(projectID, departmentID string) <-chan *redis.Message {
		t.Helper()
		ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: projectID, DepartmentID: departmentID})
		sub, err := f.bus.SubscribeProject(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sub.Close() })
		return sub.Channel()
	}
	projectMessages := subscribe(target.ID, department.ID)
	ownerMessages := subscribe(f.app.ProjectID, f.app.DepartmentID)
	defaultMessages := subscribe(database.GlobalDefaultProjectID(), department.ID)
	expect := func(messages <-chan *redis.Message, resource string) {
		t.Helper()
		select {
		case got := <-messages:
			if got == nil || got.Payload != resource {
				t.Fatalf("通知跨部门或次序错误：%+v，预期 %s", got, resource)
			}
		case <-time.After(time.Second):
			t.Fatalf("未收到 %s 通知", resource)
		}
	}
	f.bus.publishChanged(f.owner, "applications", f.app.ID)
	expect(projectMessages, "applications")
	expect(ownerMessages, f.ownerChange("applications").payload())
	// 仅带部门的失效事件使用固定默认项目，已有资源仍使用冻结项目。
	departmentOnly := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: department.ID})
	f.bus.Changed(departmentOnly, "release_plans", "")
	expect(defaultMessages, "release_plans")
	f.bus.publishChanged(f.owner, "pipeline_runs", f.run.ID)
	expect(ownerMessages, f.ownerChange("pipeline_runs").payload())
	f.bus.publishChanged(f.owner, "deployments", f.deployment.ID)
	expect(ownerMessages, f.ownerChange("deployments").payload())
	f.bus.publishChanged(f.owner, "applications", f.app.ID)
	expect(projectMessages, "applications")
}

func TestGlobalDefaultNotificationsRetainDepartmentForOrdinarySubscribers(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer client.Close()
	bus := New(nil, client, "global-default-test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer bus.Close()
	subscribe := func(department string, all bool) *redis.PubSub {
		t.Helper()
		ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: database.GlobalDefaultProjectID(), DepartmentID: department, AllDepartments: all})
		sub, err := bus.SubscribeProject(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sub.Close() })
		return sub
	}
	a, b, admin := subscribe("synthetic-a", false), subscribe("synthetic-b", false), subscribe("synthetic-a", true)
	pipe := client.Pipeline()
	bus.publishProjectState(t.Context(), pipe, database.GlobalDefaultProjectID(), "synthetic-a", "applications")
	bus.publishProjectState(t.Context(), pipe, database.GlobalDefaultProjectID(), "synthetic-b", "pipeline_runs")
	if _, err := pipe.Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect := func(sub *redis.PubSub, want string) {
		t.Helper()
		select {
		case got := <-sub.Channel():
			if got == nil || got.Payload != want {
				t.Fatalf("通知串部门或顺序错误: got=%+v want=%s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("应有通知未收到")
		}
	}
	expect(a, "applications")
	expect(b, "pipeline_runs")
	expect(admin, "applications")
	expect(admin, "pipeline_runs")
	for _, sub := range []*redis.PubSub{a, b} {
		select {
		case got := <-sub.Channel():
			t.Fatalf("普通订阅泄露其他部门: %+v", got)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
