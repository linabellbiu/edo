package realtime

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"edo/internal/database"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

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
