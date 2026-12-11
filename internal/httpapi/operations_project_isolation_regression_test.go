package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/monitor"
	"edo/internal/scheduler"
)

func operationsRegressionProject(t *testing.T, fixture *operationsContractFixture) string {
	t.Helper()
	project := model.Project{
		ID: uuid.NewString(), DepartmentID: database.DefaultDepartmentID, Name: "隔离复现项目",
		IsActive: true, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := fixture.db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	return project.ID
}

func TestOperationsRegressionMonitorChecksRespectDepartmentScope(t *testing.T) {
	fixture := newOperationsContractFixture(t)
	otherProject := operationsRegressionProject(t, fixture)
	testProjectScopes.Store(fixture.cookie.Value, otherProject)
	created := fixture.request(t, http.MethodPost, "/api/v1/monitor-rules", map[string]any{
		"name": "other-project-rule", "endpoint": "https://monitor.example.invalid/health",
		"method": "GET", "expected_status_min": 200, "expected_status_max": 299,
		"timeout_seconds": 3, "interval_seconds": 60, "failure_threshold": 2, "recovery_threshold": 2,
	}, http.StatusCreated)
	ruleID := operationsID(t, created, "rule")
	check := model.MonitorCheck{
		ID: uuid.NewString(), RuleID: ruleID, JobID: "other-project-check", Status: model.MonitorUnhealthy,
		ErrorMessage: "other-project-private-monitor-result", CheckedAt: time.Now().UTC(),
	}
	if err := fixture.db.Create(&check).Error; err != nil {
		t.Fatal(err)
	}
	testProjectScopes.Store(fixture.cookie.Value, database.DefaultProjectID(database.DefaultDepartmentID))
	role := createRoleForHTTPTest(t, fixture.router, fixture.cookie, "monitor-probe-reader", []string{"monitor.read", "repository.read"})
	createUserForHTTPTest(t, fixture.router, fixture.cookie, "monitor-probe-reader", "", []string{role})
	reader := loginForDepartmentTest(t, fixture.router, "monitor-probe-reader")
	shared := performJSONRequest(t, fixture.router, http.MethodGet, "/api/v1/monitor-rules/"+ruleID+"/checks", nil, reader)
	if shared.Code != http.StatusOK || !strings.Contains(shared.Body.String(), check.ID) {
		t.Fatalf("同部门跨项目应能查看监控记录: status=%d body=%s", shared.Code, shared.Body.String())
	}
	departmentID := createDepartmentForHTTPTest(t, fixture.router, fixture.cookie, "监控隔离部门")
	var foreignRule model.MonitorRule
	if err := fixture.db.First(&foreignRule, "uuid = ?", ruleID).Error; err != nil {
		t.Fatal(err)
	}
	foreignRule.RowID, foreignRule.ID, foreignRule.Name = 0, uuid.NewString(), "foreign-department-rule"
	foreignRule.DepartmentID, foreignRule.ProjectID = departmentID, database.DefaultProjectID(departmentID)
	if err := fixture.db.Create(&foreignRule).Error; err != nil {
		t.Fatal(err)
	}
	foreignCheck := model.MonitorCheck{ID: uuid.NewString(), RuleID: foreignRule.ID, JobID: "foreign-department-check", Status: model.MonitorUnhealthy, ErrorMessage: "foreign-department-private-monitor-result", CheckedAt: time.Now().UTC()}
	if err := fixture.db.Create(&foreignCheck).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{foreignRule.ID, uuid.NewString()} {
		response := performJSONRequest(t, fixture.router, http.MethodGet, "/api/v1/monitor-rules/"+id+"/checks", nil, reader)
		var failure errorResponse
		if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil || response.Code != http.StatusNotFound || failure.Code != "monitor_rule_not_found" {
			t.Fatalf("范围外与不存在的监控规则均应返回404: status=%d body=%s err=%v", response.Code, response.Body.String(), err)
		}
		assertOperationsRedacted(t, response, foreignCheck.ErrorMessage, foreignCheck.ID, foreignRule.ID)
	}
	allowed := fixture.request(t, http.MethodGet, "/api/v1/monitor-rules/"+ruleID+"/checks?project_id="+otherProject, nil, http.StatusOK)
	if !strings.Contains(allowed.Body.String(), check.ID) {
		t.Fatal("本项目的监控记录没有正常返回")
	}
	noMonitorRole := createRoleForHTTPTest(t, fixture.router, fixture.cookie, "monitor-regression-denied", []string{"repository.read"})
	createUserForHTTPTest(t, fixture.router, fixture.cookie, "monitor-regression-denied", "", []string{noMonitorRole})
	deniedUser := loginForDepartmentTest(t, fixture.router, "monitor-regression-denied")
	denied := performJSONRequest(t, fixture.router, http.MethodGet, "/api/v1/monitor-rules/"+ruleID+"/checks", nil, deniedUser)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("缺少监控权限的请求应保持403: status=%d body=%s", denied.Code, denied.Body.String())
	}
}

func TestOperationsRegressionBackgroundJobsKeepSavedProject(t *testing.T) {
	for _, kind := range []string{"monitor.check", "scheduler.execute"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newOperationsContractFixture(t)
			projectID := operationsRegressionProject(t, fixture)
			testProjectScopes.Store(fixture.cookie.Value, projectID)
			now := time.Now().UTC()
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			if kind == "monitor.check" {
				created := fixture.request(t, http.MethodPost, "/api/v1/monitor-rules", map[string]any{
					"name": "custom-project-rule", "endpoint": "https://monitor.example.invalid/health",
					"method": "GET", "expected_status_min": 200, "expected_status_max": 299,
					"timeout_seconds": 3, "interval_seconds": 60, "failure_threshold": 2, "recovery_threshold": 2,
				}, http.StatusCreated)
				id := operationsID(t, created, "rule")
				if err := fixture.db.Model(&model.MonitorRule{}).Where(&model.MonitorRule{ID: id}).Update("next_run_at", now.Add(-time.Minute)).Error; err != nil {
					t.Fatal(err)
				}
				if err := monitor.NewService(fixture.db, nil, nil, nil, 4, logger).EnqueueDue(context.Background(), now); err != nil {
					t.Fatal(err)
				}
			} else {
				channelID := fixture.createChannel(t, "custom-project-notify")
				created := fixture.request(t, http.MethodPost, "/api/v1/schedules", map[string]any{
					"name": "custom-project-schedule", "cron_expression": "*/5 * * * *", "action": "notification",
					"payload": map[string]any{"channel_id": channelID, "title": "定时测试", "message": "等待定时触发", "severity": "info"},
				}, http.StatusCreated)
				id := operationsID(t, created, "schedule")
				if err := fixture.db.Model(&model.ScheduledTask{}).Where(&model.ScheduledTask{ID: id}).Update("next_run_at", now.Add(-time.Minute)).Error; err != nil {
					t.Fatal(err)
				}
				if err := scheduler.NewService(fixture.db, nil, 4, logger).EnqueueDue(context.Background(), now); err != nil {
					t.Fatal(err)
				}
			}
			var job model.Job
			if err := fixture.db.Where("kind = ?", kind).First(&job).Error; err != nil {
				t.Fatal(err)
			}
			if job.DepartmentID != database.DefaultDepartmentID {
				t.Fatalf("后台任务部门未跟随来源: got=%s", job.DepartmentID)
			}
			if job.ProjectID != projectID {
				t.Fatalf("后台任务没有继承来源的项目: kind=%s got=%s want=%s", kind, job.ProjectID, projectID)
			}
			var event model.OutboxEvent
			if err := fixture.db.Where(&model.OutboxEvent{AggregateID: job.ID}).First(&event).Error; err != nil {
				t.Fatal(err)
			}
			if event.DepartmentID != job.DepartmentID {
				t.Fatal("Outbox 未继承来源部门")
			}
			if event.ProjectID != projectID {
				t.Fatal("Outbox 没有继承来源的项目")
			}
		})
	}
}

func TestOperationsRegressionMonitorCreationFreezesValidatedSource(t *testing.T) {
	var deps Dependencies
	fixture := newOperationsContractFixture(t, func(value *Dependencies, _ *gorm.DB) { deps = *value })
	role := createRoleForHTTPTest(t, fixture.router, fixture.cookie, "monitor-source-manager", []string{"monitor.read", "monitor.create", "monitor.update"})
	userID := createUserForHTTPTest(t, fixture.router, fixture.cookie, "monitor-source-manager", "", []string{role})
	actor := loginForDepartmentTest(t, fixture.router, "monitor-source-manager")
	admin, err := deps.Accounts.FindByUsername(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	defaultProject := database.DefaultProjectID(database.DefaultDepartmentID)
	if err := deps.Access.RemoveProjectMember(t.Context(), admin, defaultProject, userID); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, projectID string, input any) *httptest.ResponseRecorder {
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		r.AddCookie(actor)
		r.Header.Set("Content-Type", "application/json")
		if projectID != "" {
			r.Header.Set("X-EDO-Project-ID", projectID)
		}
		response := httptest.NewRecorder()
		fixture.router.ServeHTTP(response, r)
		return response
	}
	defaultRule := request(http.MethodPost, "/api/v1/monitor-rules", "", channelReferenceProbeInput("monitor", "department-default-source", ""))
	if defaultRule.Code != http.StatusCreated {
		t.Fatalf("无项目成员资格仍应允许部门监控创建: status=%d body=%s", defaultRule.Code, defaultRule.Body.String())
	}
	var saved model.MonitorRule
	if err := fixture.db.First(&saved, "uuid = ?", operationsID(t, defaultRule, "rule")).Error; err != nil || saved.ProjectID != defaultProject || saved.DepartmentID != database.DefaultDepartmentID {
		t.Fatalf("未选择项目时来源不准确: %+v err=%v", saved, err)
	}
	sourceProject := operationsRegressionProject(t, fixture)
	foreignDepartment := createDepartmentForHTTPTest(t, fixture.router, fixture.cookie, "监控来源外部部门")
	foreignProject := database.DefaultProjectID(foreignDepartment)
	if err := deps.Access.AddProjectMember(t.Context(), admin, foreignProject, userID); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{sourceProject, foreignProject, uuid.NewString()} {
		response := request(http.MethodPost, "/api/v1/monitor-rules", source, channelReferenceProbeInput("monitor", "forbidden-monitor-source", ""))
		if response.Code != http.StatusForbidden {
			t.Fatalf("不可用或跨部门来源必须拒绝: source=%s status=%d body=%s", source, response.Code, response.Body.String())
		}
	}
	if err := deps.Access.AddProjectMember(t.Context(), admin, sourceProject, userID); err != nil {
		t.Fatal(err)
	}
	testProjectScopes.Store(fixture.cookie.Value, sourceProject)
	channelID := fixture.createChannel(t, "monitor-source-channel")
	testProjectScopes.Store(fixture.cookie.Value, defaultProject)
	created := request(http.MethodPost, "/api/v1/monitor-rules", sourceProject, channelReferenceProbeInput("monitor", "validated-source-monitor", channelID))
	if created.Code != http.StatusCreated {
		t.Fatalf("已核验来源无法创建: status=%d body=%s", created.Code, created.Body.String())
	}
	id := operationsID(t, created, "rule")
	if err := deps.Access.RemoveProjectMember(t.Context(), admin, sourceProject, userID); err != nil {
		t.Fatal(err)
	}
	updated := request(http.MethodPut, "/api/v1/monitor-rules/"+id, foreignProject, channelReferenceProbeInput("monitor", "preserved-source-monitor", channelID))
	if updated.Code != http.StatusOK {
		t.Fatalf("部门更新不应依赖来源项目成员资格或当前项目: status=%d body=%s", updated.Code, updated.Body.String())
	}
	saved = model.MonitorRule{}
	if err := fixture.db.First(&saved, "uuid = ?", id).Error; err != nil || saved.ProjectID != sourceProject || saved.DepartmentID != database.DefaultDepartmentID || saved.NotificationChannelID != channelID {
		t.Fatalf("切换项目或撤销项目成员改变监控来源: %+v err=%v", saved, err)
	}
	checks := request(http.MethodGet, "/api/v1/monitor-rules/"+id+"/checks", sourceProject, nil)
	if checks.Code != http.StatusOK {
		t.Fatalf("撤销项目成员不应撤销部门监控读取: status=%d body=%s", checks.Code, checks.Body.String())
	}
	var count int64
	if err := fixture.db.Model(&model.MonitorRule{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("被拒绝来源产生规则: count=%d err=%v", count, err)
	}
}
