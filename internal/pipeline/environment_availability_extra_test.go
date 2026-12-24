package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/gorm"

	"edo/internal/infrastructure"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestDeploymentEnvironmentAvailabilityRequiresExactScope(t *testing.T) {
	f := newInactiveEnvironmentGuardFixture(t)
	target := *f.plan.DeploymentTarget
	project := model.Project{ID: "22222222-2222-4222-8222-222222222222", Name: "同部门的其他项目", DepartmentID: target.DepartmentID, IsActive: true}
	if err := f.db.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*model.DeploymentTarget)
		want   bool
	}{
		{name: "同项目部门的启用环境", want: true},
		{name: "未分组主机", want: true, change: func(x *model.DeploymentTarget) { x.EnvironmentID = "" }},
		{name: "旧组不存在不影响固定主机", want: true, change: func(x *model.DeploymentTarget) { x.EnvironmentID = "11111111-1111-4111-8111-111111111111" }},
		{name: "同部门跨项目共享主机", want: true, change: func(x *model.DeploymentTarget) { x.ProjectID = project.ID }},
		{name: "跨部门", change: func(x *model.DeploymentTarget) { x.DepartmentID = "33333333-3333-4333-8333-333333333333" }},
		{name: "基础设施不按项目缩减", want: true, change: func(x *model.DeploymentTarget) { x.ProjectID = "" }},
		{name: "一台主机缺失不能判整组可用", change: func(x *model.DeploymentTarget) { x.HostIDs = []string{x.HostID, "missing-host"} }},
		{name: "固定主机缺失", change: func(x *model.DeploymentTarget) { x.HostIDs = nil; x.HostID = "missing-host" }},
		{name: "没有固定主机", change: func(x *model.DeploymentTarget) { x.HostIDs = nil; x.HostID = "" }},
		{name: "全部取消不能回退旧单主机", change: func(x *model.DeploymentTarget) { x.HostIDs = []string{} }},
		{name: "重复主机不能判定可用", change: func(x *model.DeploymentTarget) { x.HostIDs = []string{x.HostID, x.HostID} }},
		{name: "空部门", change: func(x *model.DeploymentTarget) { x.DepartmentID = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := target
			if tc.change != nil {
				tc.change(&candidate)
			}
			available, err := f.service.deploymentEnvironmentAvailable(context.Background(), f.db, candidate, "test_environment_scope")
			if err != nil || available != tc.want {
				t.Fatalf("环境可用性未按完整范围判定: available=%t want=%t err=%v", available, tc.want, err)
			}
		})
	}
	f.disableHost(t)
	if available, err := f.service.deploymentEnvironmentAvailable(context.Background(), f.db, target, "test_environment_disabled"); err != nil || available {
		t.Fatalf("正常停用后仍可用于新配置: available=%t err=%v", available, err)
	}
}

func expectInfrastructureBinding(mock sqlmock.Sqlmock, target model.DeploymentTarget) *sqlmock.ExpectedQuery {
	return mock.ExpectQuery(`SELECT .* FROM projects AS p LEFT JOIN project_infrastructure_authorizations AS a .*LEFT JOIN users AS u .*WHERE p.uuid = .*`).WithArgs("", true, target.ProjectID, 1)
}

func TestDeploymentEnvironmentAvailabilityUsesSuppliedDatabaseAndSafeFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "显式数据库正常返回"
		if fail {
			name = "显式数据库故障安全返回并记录诊断"
		}
		t.Run(name, func(t *testing.T) {
			// service.db 是另一个无查询预期的 Mock；误用它将使两边的预期均失败。
			service, _ := newPipelineMockService(t)
			database, mock := testutil.NewSQLMock(t)
			target := model.DeploymentTarget{ID: "11111111-1111-4111-8111-111111111111", HostID: "22222222-2222-4222-8222-222222222222", ProjectID: "33333333-3333-4333-8333-333333333333", DepartmentID: "44444444-4444-4444-8444-444444444444"}
			var log bytes.Buffer
			service.logger = slog.New(slog.NewJSONHandler(&log, nil))
			canary := errors.New("ONLY_INTERNAL_ENVIRONMENT_LOOKUP_CANARY")
			expectInfrastructureBinding(mock, target).WillReturnRows(sqlmock.NewRows([]string{"project_department", "active", "independent"}).AddRow(target.DepartmentID, true, false))
			query := mock.ExpectQuery(`SELECT .* FROM "hosts"`).WithArgs(target.HostID, target.DepartmentID, true)
			if fail {
				query.WillReturnError(canary)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"uuid", "project_id", "department_id", "is_active"}).AddRow(target.HostID, target.ProjectID, target.DepartmentID, true))
			}
			available, err := service.deploymentEnvironmentAvailable(context.Background(), database, target, "test_explicit_environment_database")
			if fail {
				if available || err != errDeploymentEnvironmentCheckFailed || errors.Is(err, canary) || bytes.Contains([]byte(err.Error()), []byte(canary.Error())) {
					t.Fatalf("数据库故障没有转换为固定安全错误: available=%t err=%v", available, err)
				}
				assertEnvironmentFailureDiagnostic(t, log.Bytes(), "test_explicit_environment_database", target, canary)
			} else if err != nil || !available || log.Len() != 0 {
				t.Fatalf("显式数据库的正常结果未被使用: available=%t err=%v logs=%d", available, err, log.Len())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInactiveEnvironmentAllowsDraftSaveAndWorkflowDeactivation(t *testing.T) {
	for _, legacyActive := range []bool{false, true} {
		name := "保留停用草稿"
		if legacyActive {
			name = "允许停用历史不一致工作流"
		}
		t.Run(name, func(t *testing.T) {
			f := newInactiveEnvironmentGuardFixture(t)
			f.disableHost(t)
			if legacyActive {
				// 仅隔离数据库夹具构造历史不一致状态，用于验证安全停用入口仍可用。
				// 不把这次直接播种描述为用户可通过正常接口形成的操作序列。
				if err := f.db.Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.draft.ID).Update("is_active", true).Error; err != nil {
					t.Fatal(err)
				}
			}
			var before model.ReleaseWorkflow
			if err := f.db.First(&before, "uuid = ?", f.draft.ID).Error; err != nil {
				t.Fatal(err)
			}
			beforeGraph, err := json.Marshal([]any{before.Source, before.Stages})
			if err != nil {
				t.Fatal(err)
			}
			input := inactiveEnvironmentWorkflowInput(&before, false)
			input.Name += " 草稿保留"
			result, err := f.service.SaveApplicationWorkflow(context.Background(), f.application.ID, before.ID, "admin", input)
			if err != nil || result == nil || result.Workflow == nil || result.Valid || result.Workflow.IsActive || result.Workflow.Revision != before.Revision+1 {
				t.Fatalf("环境不可用阻断了安全草稿或停用: result=%+v err=%v", result, err)
			}
			if !hasWorkflowIssue(result.Issues, "deployment_environment_unavailable") || hasWorkflowIssue(result.Issues, "deployment_environment_check_failed") {
				t.Fatalf("已知停用环境的问题分类不正确: %+v", result.Issues)
			}
			var after model.ReleaseWorkflow
			if err := f.db.First(&after, "uuid = ?", before.ID).Error; err != nil {
				t.Fatal(err)
			}
			afterGraph, err := json.Marshal([]any{after.Source, after.Stages})
			if err != nil {
				t.Fatal(err)
			}
			if after.IsActive || after.Revision != before.Revision+1 || after.Name != input.Name || !bytes.Equal(afterGraph, beforeGraph) {
				t.Fatal("草稿未正常持久化，或停用修改了业务图")
			}
		})
	}
}

func TestWorkflowEnvironmentDatabaseFailureIsNotReportedAsUnavailable(t *testing.T) {
	f := newInactiveEnvironmentGuardFixture(t)
	var log bytes.Buffer
	f.service.logger = slog.New(slog.NewJSONHandler(&log, nil))
	canary := errors.New("ONLY_INTERNAL_WORKFLOW_ENVIRONMENT_CANARY")
	const callback = "test:environment_lookup_error_only"
	hits := 0
	if err := f.db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "hosts" {
			hits++
			tx.AddError(canary)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Query().Remove(callback) })
	result, err := f.service.ValidateApplicationWorkflow(context.Background(), f.application.ID, f.draft.ID, inactiveEnvironmentWorkflowInput(f.draft, true))
	if err != nil || result == nil || result.Valid || hits == 0 {
		t.Fatalf("公共校验未保留数据库故障为安全配置问题: result=%+v err=%v hits=%d", result, err, hits)
	}
	if !hasWorkflowIssue(result.Issues, "deployment_environment_check_failed") || hasWorkflowIssue(result.Issues, "deployment_environment_unavailable") {
		t.Fatalf("内部故障被误报为已知环境不可用: %+v", result.Issues)
	}
	for _, issue := range result.Issues {
		if issue.Code == "deployment_environment_check_failed" && (issue.Message != errDeploymentEnvironmentCheckFailed.Error() || issue.NodeID != "deploy" || issue.StageID == "") {
			t.Fatalf("校验问题未包含安全消息与准确节点位置: %+v", issue)
		}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte(canary.Error())) {
		t.Fatal("公共校验结果泄露了内部数据库错误")
	}
	assertEnvironmentFailureDiagnostic(t, log.Bytes(), "pipeline_workflow_validate_environment", *f.plan.DeploymentTarget, canary)
}

func assertEnvironmentFailureDiagnostic(t *testing.T, data []byte, operation string, target model.DeploymentTarget, original error) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			if errors.Is(err, io.EOF) {
				t.Fatal("缺少环境校验内部错误日志")
			}
			t.Fatalf("内部日志不是结构化 JSON: %v", err)
		}
		if row["operation"] != operation {
			continue
		}
		for key, value := range map[string]string{"level": "ERROR", "operation": operation, "deployment_target_id": target.ID, "project_id": target.ProjectID, "department_id": target.DepartmentID, "err": original.Error()} {
			if row[key] != value {
				t.Errorf("内部诊断字段不完整或原错误丢失: field=%s got=%v", key, row[key])
			}
		}
		return
	}
}

func TestKubernetesTargetAvailabilityWithoutEnvironmentUsesExactClusterScope(t *testing.T) {
	for _, scenario := range []string{"available", "missing", "database-failed"} {
		t.Run(scenario, func(t *testing.T) {
			service, _ := newPipelineMockService(t)
			db, mock := testutil.NewSQLMock(t)
			target := model.DeploymentTarget{Platform: model.DeploymentKubernetes, RuntimeID: "cluster-id", ProjectID: "project-id", DepartmentID: "department-id"}
			var log bytes.Buffer
			service.logger = slog.New(slog.NewJSONHandler(&log, nil))
			canary := errors.New("ONLY_INTERNAL_CLUSTER_LOOKUP_CANARY")
			expectInfrastructureBinding(mock, target).WillReturnRows(sqlmock.NewRows([]string{"project_department", "active", "independent"}).AddRow(target.DepartmentID, true, false))
			query := mock.ExpectQuery(`SELECT .* FROM "kubernetes_clusters"`).WithArgs(target.RuntimeID, target.DepartmentID, true, 1)
			rows := sqlmock.NewRows([]string{"uuid", "project_id", "department_id", "is_active"})
			if scenario == "database-failed" {
				query.WillReturnError(canary)
			} else {
				if scenario == "available" {
					rows.AddRow(target.RuntimeID, target.ProjectID, target.DepartmentID, true)
				}
				query.WillReturnRows(rows)
			}
			available, err := service.deploymentEnvironmentAvailable(context.Background(), db, target, "direct_cluster_check")
			if scenario == "available" {
				if err != nil || !available {
					t.Fatalf("独立集群被主机组阻断: available=%v err=%v", available, err)
				}
			} else if scenario == "missing" {
				if err != nil || available {
					t.Fatalf("缺失或跨范围集群未阻断: available=%v err=%v", available, err)
				}
			} else if available || err != errDeploymentClusterCheckFailed || bytes.Contains([]byte(err.Error()), []byte(canary.Error())) || !bytes.Contains(log.Bytes(), []byte(canary.Error())) {
				t.Fatalf("集群查询失败没有安全提示及内部诊断: available=%v err=%v", available, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDeploymentInfrastructureModeLookupUsesSuppliedDatabaseAndSafeFailure(t *testing.T) {
	service, _ := newPipelineMockService(t)
	db, mock := testutil.NewSQLMock(t)
	target := model.DeploymentTarget{ID: "target", ProjectID: "project", DepartmentID: "department", HostID: "host", Platform: model.DeploymentSSH}
	var log bytes.Buffer
	service.logger = slog.New(slog.NewJSONHandler(&log, nil))
	canary := errors.New("ONLY_INTERNAL_INFRASTRUCTURE_MODE_CANARY")
	expectInfrastructureBinding(mock, target).WillReturnError(canary)
	available, err := service.deploymentEnvironmentAvailable(context.Background(), db, target, "mode_lookup_failure")
	if available || !errors.Is(err, infrastructure.ErrUnavailable) || errors.Is(err, canary) || bytes.Contains([]byte(err.Error()), []byte(canary.Error())) {
		t.Fatalf("模式查询失败泄漏或被伪装为空: %v %v", available, err)
	}
	if !bytes.Contains(log.Bytes(), []byte(canary.Error())) || !bytes.Contains(log.Bytes(), []byte("infrastructure_use_load")) || !bytes.Contains(log.Bytes(), []byte(target.ProjectID)) {
		t.Fatalf("模式读取缺少原始诊断: %s", log.Bytes())
	}
}
