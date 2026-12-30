package realtime

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

type applicationNotificationFixture struct {
	db          *gorm.DB
	bus         *Bus
	owner       context.Context
	app         model.Application
	run         model.PipelineRun
	deployment  model.DeploymentRecord
	targets     []model.Project
	assignments []model.ApplicationProjectAssignment
	messages    <-chan *redis.Message
}

func newApplicationNotificationFixture(t *testing.T) *applicationNotificationFixture {
	t.Helper()
	db := testutil.NewDatabase(t)
	ownerProject := database.DefaultProjectID(database.DefaultDepartmentID)
	owner := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: ownerProject, DepartmentID: database.DefaultDepartmentID})
	repository := model.GitRepository{ID: uuid.NewString(), Name: "通知关联仓库"}
	app := model.Application{ID: uuid.NewString(), Name: "notification_selected", RepositoryID: repository.ID, Description: "never-return-app-body"}
	otherApp := model.Application{ID: uuid.NewString(), Name: "notification_other", RepositoryID: repository.ID}
	run := model.PipelineRun{ID: uuid.NewString(), ApplicationID: app.ID, WorkflowSnapshot: "never-return-run-body"}
	deployment := model.DeploymentRecord{ID: uuid.NewString(), ApplicationID: app.ID, CommandScript: "never-return-deployment-body"}
	targets := []model.Project{
		{ID: uuid.NewString(), Name: "通知目标一", DepartmentID: database.DefaultDepartmentID, IsActive: true},
		{ID: uuid.NewString(), Name: "通知目标二", DepartmentID: database.DefaultDepartmentID, IsActive: true},
		{ID: uuid.NewString(), Name: "其他应用的目标", DepartmentID: database.DefaultDepartmentID, IsActive: true},
		{ID: uuid.NewString(), Name: "停用通知目标", DepartmentID: database.DefaultDepartmentID, IsActive: false},
	}
	assignments := []model.ApplicationProjectAssignment{
		{ID: uuid.NewString(), ApplicationID: app.ID, TargetProjectID: targets[0].ID},
		{ID: uuid.NewString(), ApplicationID: app.ID, TargetProjectID: targets[1].ID},
		{ID: uuid.NewString(), ApplicationID: otherApp.ID, TargetProjectID: targets[2].ID},
		{ID: uuid.NewString(), ApplicationID: app.ID, TargetProjectID: targets[3].ID},
	}
	for _, value := range []any{&repository, &app, &otherApp, &run, &deployment, &targets, &assignments} {
		if err := db.WithContext(owner).Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), DB: 3})
	t.Cleanup(func() { _ = client.Close() })
	bus := New(db, client, "shared-notification", slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(bus.Close)
	channels := []string{bus.prefix + "project:" + ownerProject, bus.prefix + "department:" + database.DefaultDepartmentID, bus.prefix + "administrators"}
	for _, target := range targets {
		channels = append(channels, bus.prefix+"project:"+target.ID)
	}
	subscription := client.Subscribe(t.Context(), channels...)
	t.Cleanup(func() { _ = subscription.Close() })
	for range channels {
		if _, err := subscription.Receive(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return &applicationNotificationFixture{db: db, bus: bus, owner: owner, app: app, run: run, deployment: deployment, targets: targets, assignments: assignments, messages: subscription.Channel()}
}

func (f *applicationNotificationFixture) expect(t *testing.T, resource string, sharedTargets ...string) {
	t.Helper()
	f.receive(t, resource, sharedTargets...)
	select {
	case message := <-f.messages:
		t.Fatalf("无关、停用或已撤销项目收到了额外通知: %+v", message)
	case <-time.After(30 * time.Millisecond):
	}
}

func (f *applicationNotificationFixture) ownerChange(resource string) Change {
	switch resource {
	case "applications", "application_sync":
		if resource == "applications" && f.app.DeletedAt.Valid {
			return Change{Resource: resource}
		}
		return Change{Resource: resource, ID: f.app.ID}
	case "pipeline_runs":
		return Change{Resource: resource, ID: f.run.ID, ApplicationID: f.app.ID, WorkflowID: f.run.WorkflowID}
	case "deployments", "deployment_runtime":
		return Change{Resource: resource, ID: f.deployment.ID, ApplicationID: f.app.ID}
	default:
		return Change{Resource: resource}
	}
}

func (f *applicationNotificationFixture) receive(t *testing.T, resource string, sharedTargets ...string) {
	t.Helper()
	wanted := map[string]bool{
		f.bus.prefix + "project:" + f.app.ProjectID:       true,
		f.bus.prefix + "department:" + f.app.DepartmentID: true,
		f.bus.prefix + "administrators":                   true,
	}
	for _, target := range sharedTargets {
		wanted[f.bus.prefix+"project:"+target] = true
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for len(wanted) > 0 {
		select {
		case message := <-f.messages:
			if message == nil || !wanted[message.Channel] {
				t.Fatalf("共享通知范围错误: %+v", message)
			}
			expected := resource
			if message.Channel == f.bus.prefix+"project:"+f.app.ProjectID {
				expected = f.ownerChange(resource).payload()
			}
			if message.Payload != expected {
				t.Fatalf("共享通知范围或纯资源类型载荷错误: %+v", message)
			}
			delete(wanted, message.Channel)
		case <-deadline.C:
			t.Fatalf("缺少预期通知: %+v", wanted)
		}
	}
}

func TestAssignedProjectsOnlyReceiveApplicationChanges(t *testing.T) {
	f := newApplicationNotificationFixture(t)
	var targetQueries atomic.Int32
	callback := "test:count_application_notification_targets"
	if err := f.db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "application_project_assignments") {
			targetQueries.Add(1)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove(callback) })
	f.bus.publishChanged(f.owner, "applications", f.app.ID)
	f.expect(t, "applications", f.targets[0].ID, f.targets[1].ID)
	if got := targetQueries.Swap(0); got != 1 {
		t.Fatalf("应用变更应批量读取访问项目一次，实际=%d", got)
	}
	for _, item := range []struct{ resource, id string }{
		{"application_sync", f.app.ID}, {"pipeline_runs", f.run.ID}, {"deployments", f.deployment.ID},
	} {
		f.bus.publishChanged(f.owner, item.resource, item.id)
		f.expect(t, item.resource)
		if got := targetQueries.Load(); got != 0 {
			t.Fatalf("%s 不应读取应用分配关系，实际=%d", item.resource, got)
		}
	}
	if err := f.db.Delete(&model.ApplicationProjectAssignment{}, "uuid = ?", f.assignments[1].ID).Error; err != nil {
		t.Fatal(err)
	}
	f.bus.publishChanged(f.owner, "applications", f.app.ID)
	f.expect(t, "applications", f.targets[0].ID)
	f.bus.publishChanged(f.owner, "pipeline_runs", f.run.ID)
	f.expect(t, "pipeline_runs")
	if err := f.db.WithContext(f.owner).Delete(&f.app).Error; err != nil {
		t.Fatal(err)
	}
	f.bus.publishChanged(f.owner, "applications", f.app.ID)
	f.expect(t, "applications")
	f.bus.publishChanged(f.owner, "deployments", f.deployment.ID)
	f.expect(t, "deployments")
}

func TestApplicationNotificationTargetLookupDoesNotBlockChanged(t *testing.T) {
	f := newApplicationNotificationFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	callback := "test:block_application_notification_targets"
	if err := f.db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.TableExpr != nil && strings.Contains(tx.Statement.TableExpr.SQL, "application_project_assignments") {
			enteredOnce.Do(func() { close(entered) })
			select {
			case <-release:
			case <-tx.Statement.Context.Done():
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove(callback) })
	f.bus.Changed(f.owner, "applications", f.app.ID)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("后台通知未读取应用访问项目")
	}
	returned := make(chan struct{})
	go func() {
		f.bus.Changed(f.owner, "pipeline_runs", f.run.ID)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("访问项目读取阻塞了其他业务的通知入口")
	}
	unblock()
	f.receive(t, "applications", f.targets[0].ID, f.targets[1].ID)
	f.expect(t, "pipeline_runs")
}
