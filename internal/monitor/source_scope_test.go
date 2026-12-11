package monitor

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/notification"
)

func TestMonitorSharedRuleKeepsSourceForChannelsJobsAndAlerts(t *testing.T) {
	service, notifier, db, _ := newMonitorTestService(t, &sequenceHTTPClient{statusCodes: []int{500}})
	sourceProject, selectedProject := uuid.NewString(), uuid.NewString()
	for _, id := range []string{sourceProject, selectedProject} {
		if err := db.Create(&model.Project{ID: id, DepartmentID: database.DefaultDepartmentID, Name: id, IsActive: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	source := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: "monitor-owner", DepartmentID: database.DefaultDepartmentID, ProjectID: sourceProject})
	selected := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: "department-manager", DepartmentID: database.DefaultDepartmentID, ProjectID: selectedProject})
	channelEndpoint := "https://notify.example.com/source"
	sourceChannel, err := notifier.CreateChannel(source, "monitor-owner", notification.ChannelInput{Name: "source-alerts", Type: model.NotificationChannelWebhook, Endpoint: &channelEndpoint})
	if err != nil {
		t.Fatal(err)
	}
	foreignChannel, err := notifier.CreateChannel(selected, "department-manager", notification.ChannelInput{Name: "selected-alerts", Type: model.NotificationChannelWebhook, Endpoint: &channelEndpoint})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "https://service.example.com/health"
	input := Input{Name: "source-scoped-monitor", Endpoint: &endpoint, Method: http.MethodGet, ExpectedStatusMin: 200, ExpectedStatusMax: 299, TimeoutSeconds: 5, IntervalSeconds: 60, FailureThreshold: 1, RecoveryThreshold: 1, NotificationChannelID: sourceChannel.ID}
	rule, err := service.Create(source, "monitor-owner", input)
	if err != nil {
		t.Fatal(err)
	}
	// 部门共享允许从其他项目编辑，但不能把其项目内渠道引入原规则。
	if _, err := service.Update(selected, rule.ID, input); err != nil {
		t.Fatalf("原渠道应按保存归属校验: %v", err)
	}
	input.NotificationChannelID = foreignChannel.ID
	if _, err := service.Update(selected, rule.ID, input); !errors.Is(err, ErrInvalidRule) {
		t.Fatalf("跨项目渠道未拒绝: %v", err)
	}
	var saved model.MonitorRule
	if err := db.First(&saved, "uuid = ?", rule.ID).Error; err != nil || saved.ProjectID != sourceProject || saved.NotificationChannelID != sourceChannel.ID {
		t.Fatalf("更新改变规则来源或渠道: %+v err=%v", saved, err)
	}
	now := time.Now().UTC().Add(time.Second)
	if err := service.EnqueueDue(selected, now); err != nil {
		t.Fatal(err)
	}
	var jobs []model.Job
	if err := db.Find(&jobs).Error; err != nil || len(jobs) != 1 {
		t.Fatalf("原规则未准确排队: jobs=%d err=%v", len(jobs), err)
	}
	if jobs[0].ProjectID != sourceProject || jobs[0].DepartmentID != saved.DepartmentID {
		t.Fatalf("检查任务未冻结来源: %+v", jobs[0])
	}
	if err := service.Execute(selected, TaskPayload{RuleID: rule.ID, ScheduledAt: saved.NextRunAt}, jobs[0].ID); err != nil {
		t.Fatal(err)
	}
	var notifications []model.Notification
	if err := db.Find(&notifications).Error; err != nil || len(notifications) != 1 {
		t.Fatalf("告警未生成: notifications=%d err=%v", len(notifications), err)
	}
	if notifications[0].ProjectID != sourceProject || notifications[0].DepartmentID != saved.DepartmentID || notifications[0].ChannelID != sourceChannel.ID {
		t.Fatalf("告警未使用原规则渠道及归属: %+v", notifications[0])
	}
	var events []model.OutboxEvent
	if err := db.Find(&events).Error; err != nil || len(events) != 2 {
		t.Fatalf("检查及通知Outbox数量错误: count=%d err=%v", len(events), err)
	}
	for _, event := range events {
		if event.ProjectID != sourceProject || event.DepartmentID != saved.DepartmentID {
			t.Fatalf("派生Outbox归属漂移: %+v", event)
		}
	}
}

func TestMonitorAlertRejectsLegacyForeignProjectChannel(t *testing.T) {
	service, notifier, db, _ := newMonitorTestService(t, &sequenceHTTPClient{statusCodes: []int{500}})
	foreignProject := model.Project{ID: uuid.NewString(), DepartmentID: database.DefaultDepartmentID, Name: "通知外部项目", IsActive: true}
	if err := db.Create(&foreignProject).Error; err != nil {
		t.Fatal(err)
	}
	foreignCtx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{DepartmentID: foreignProject.DepartmentID, ProjectID: foreignProject.ID})
	endpoint := "https://notify.example.com/foreign"
	channel, err := notifier.CreateChannel(foreignCtx, "admin", notification.ChannelInput{Name: "foreign-alerts", Type: model.NotificationChannelWebhook, Endpoint: &endpoint})
	if err != nil {
		t.Fatal(err)
	}
	endpoint = "https://service.example.com/health"
	rule, err := service.Create(context.Background(), "admin", Input{Name: "legacy-foreign-channel", Endpoint: &endpoint, Method: http.MethodGet, ExpectedStatusMin: 200, ExpectedStatusMax: 299, TimeoutSeconds: 5, IntervalSeconds: 60, FailureThreshold: 1, RecoveryThreshold: 1})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟历史数据绕过保存校验；后台仍须拒绝把监控结果投向其他项目。
	if err := db.Model(&model.MonitorRule{}).Where("uuid = ?", rule.ID).Update("notification_channel_id", channel.ID).Error; err != nil {
		t.Fatal(err)
	}
	payload := TaskPayload{RuleID: rule.ID, ScheduledAt: time.Now().UTC()}
	for range 2 {
		if err := service.Execute(context.Background(), payload, "legacy-foreign-channel-job"); !errors.Is(err, notification.ErrChannelNotFound) {
			t.Fatalf("历史跨项目通知未拒绝: %v", err)
		}
	}
	for _, table := range []any{&model.Notification{}, &model.Job{}, &model.OutboxEvent{}} {
		var count int64
		if err := db.Model(table).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("跨项目告警产生了通知或投递任务: table=%T count=%d err=%v", table, count, err)
		}
	}
}

func TestMonitorGlobalScanFreezesEachDepartmentAndProject(t *testing.T) {
	service, _, db, _ := newMonitorTestService(t, &sequenceHTTPClient{statusCodes: []int{200}})
	foreignDepartment := model.Department{ID: uuid.NewString(), Name: "后台监控部门", IsActive: true}
	if err := db.Create(&foreignDepartment).Error; err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{}
	endpoint := "https://service.example.com/health"
	for _, departmentID := range []string{database.DefaultDepartmentID, foreignDepartment.ID} {
		project := model.Project{ID: uuid.NewString(), DepartmentID: departmentID, Name: departmentID, IsActive: true}
		if err := db.Create(&project).Error; err != nil {
			t.Fatal(err)
		}
		scope := database.WithDepartmentScope(context.Background(), database.DepartmentScope{DepartmentID: departmentID, ProjectID: project.ID})
		if _, err := service.Create(scope, "admin", Input{Name: "global-scanned-monitor", Endpoint: &endpoint, Method: http.MethodGet, ExpectedStatusMin: 200, ExpectedStatusMax: 299, TimeoutSeconds: 5, IntervalSeconds: 60, FailureThreshold: 1, RecoveryThreshold: 1}); err != nil {
			t.Fatal(err)
		}
		expected[project.ID] = departmentID
	}
	if err := service.EnqueueDue(context.Background(), time.Now().UTC().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var jobs []model.Job
	if err := db.Find(&jobs).Error; err != nil || len(jobs) != len(expected) {
		t.Fatalf("全局扫描遗漏部门规则: jobs=%d err=%v", len(jobs), err)
	}
	for _, job := range jobs {
		departmentID, ok := expected[job.ProjectID]
		if !ok || job.DepartmentID != departmentID {
			t.Fatalf("后台任务来源漂移: %+v", job)
		}
		var event model.OutboxEvent
		if err := db.Where("aggregate_id = ?", job.ID).First(&event).Error; err != nil || event.ProjectID != job.ProjectID || event.DepartmentID != job.DepartmentID {
			t.Fatalf("Outbox未继承准确归属: %+v err=%v", event, err)
		}
		delete(expected, job.ProjectID)
	}
	if len(expected) != 0 {
		t.Fatal("全局扫描未逐个保留规则来源")
	}
}

func TestMonitorCreateRejectsExplicitMissingDepartmentScope(t *testing.T) {
	service, _, db, _ := newMonitorTestService(t, &sequenceHTTPClient{statusCodes: []int{200}})
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: "missing-department"})
	endpoint := "https://service.example.com/health"
	_, err := service.Create(ctx, "missing-department", Input{Name: "missing-department-monitor", Endpoint: &endpoint, Method: http.MethodGet, ExpectedStatusMin: 200, ExpectedStatusMax: 299, TimeoutSeconds: 5, IntervalSeconds: 60, FailureThreshold: 1, RecoveryThreshold: 1})
	if !errors.Is(err, database.ErrDepartmentScopeRequired) {
		t.Fatalf("明确缺少部门的请求不能落入默认部门: %v", err)
	}
	var count int64
	if err := db.Model(&model.MonitorRule{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("无部门请求仍创建规则: count=%d err=%v", count, err)
	}
}
