package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/applicationassignment"
	"edo/internal/model"
)

func applicationAssignmentHTTPFixture(t *testing.T) (*streamBoundaryFixture, *http.Cookie, string, string) {
	t.Helper()
	f := newStreamBoundaryFixture(t)
	admin := loginForDepartmentTest(t, f.router, "admin")
	source := createOrdinaryProjectForHTTPTest(t, f.router, admin, "应用分配源项目", f.admin.DepartmentID)
	testProjectScopes.Store(admin.Value, source)
	repositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "application-assignment-http")
	applicationID := createApplicationForDepartmentTest(t, f.router, admin, "assignment_http", repositoryID)
	role := createRoleForHTTPTest(t, f.router, admin, "application-assigner", []string{access.PermissionApplicationAssign})
	for _, id := range []string{source, f.project.ID} {
		if err := grantProjectRole(context.Background(), f.deps.Access, f.admin, id, f.user.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	return f, admin, source, applicationID
}

func applicationAssignmentHTTPGet(t *testing.T, f *streamBoundaryFixture, source, applicationID string) applicationassignment.Snapshot {
	t.Helper()
	response := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, "/applications/"+applicationID+"/project-assignments", source, nil)
	var result applicationassignment.Snapshot
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK || result.Revision == "" {
		t.Fatalf("读取应用分配失败：%d %s err=%v", response.Code, response.Body.String(), err)
	}
	return result
}

func TestApplicationAssignmentsHTTPConfirmAndRevokeWithAtomicAudit(t *testing.T) {
	f, _, source, applicationID := applicationAssignmentHTTPFixture(t)
	before := applicationAssignmentHTTPGet(t, f, source, applicationID)
	if before.Application.ID != applicationID || before.Application.OwnerProject.ID != source || len(before.AssignedProjectIDs) != 0 || len(before.Projects) != 1 || !before.Projects[0].Assignable {
		t.Fatalf("分配目录缺少真实应用、原项目或目标资格：%+v", before)
	}
	path := "/applications/" + applicationID + "/project-assignments"
	response := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPut, path, source,
		map[string]any{"project_ids": []string{f.project.ID}, "revision": before.Revision})
	var assigned applicationassignment.Snapshot
	if err := json.Unmarshal(response.Body.Bytes(), &assigned); err != nil || response.Code != http.StatusOK || len(assigned.AssignedProjectIDs) != 1 || assigned.AssignedProjectIDs[0] != f.project.ID {
		t.Fatalf("保存分配未返回完整快照：%d %s err=%v", response.Code, response.Body.String(), err)
	}
	var app model.Application
	if err := f.db.First(&app, "uuid = ?", applicationID).Error; err != nil || app.ProjectID != source || app.DepartmentID != f.admin.DepartmentID {
		t.Fatalf("分配不应迁移应用：%+v %v", app, err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		response := deliveryVariableProjectRequest(t, f, f.cookie, method, path, f.project.ID,
			map[string]any{"project_ids": []string{}, "revision": assigned.Revision})
		if response.Code != http.StatusNotFound {
			t.Fatalf("被分配项目不能继续转授原应用：method=%s status=%d body=%s", method, response.Code, response.Body.String())
		}
	}
	response = deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPut, path, source,
		map[string]any{"project_ids": []string{}, "revision": assigned.Revision})
	var cleared applicationassignment.Snapshot
	if err := json.Unmarshal(response.Body.Bytes(), &cleared); err != nil || response.Code != http.StatusOK || len(cleared.AssignedProjectIDs) != 0 || cleared.Revision == before.Revision {
		t.Fatalf("撤销后应保留原项目并产生新版本：%d %s err=%v", response.Code, response.Body.String(), err)
	}
	var audits []model.AuditLog
	if err := f.db.Where("action = ? AND result = ?", access.PermissionApplicationAssign, model.AuditSucceeded).Find(&audits).Error; err != nil || len(audits) != 2 {
		t.Fatalf("每次分配或撤销应恰有一条事务审计：count=%d err=%v", len(audits), err)
	}
	for _, entry := range audits {
		if entry.ProjectID != source || entry.ResourceID != applicationID || !strings.Contains(string(entry.Metadata), source) || !strings.Contains(string(entry.Metadata), f.project.ID) {
			t.Fatalf("审计缺少原项目和访问项目：%+v", entry)
		}
	}
}

func TestApplicationAssignmentsHTTPUsesIndependentPermission(t *testing.T) {
	f, admin, source, applicationID := applicationAssignmentHTTPFixture(t)
	before := applicationAssignmentHTTPGet(t, f, source, applicationID)
	role := createRoleForHTTPTest(t, f.router, admin, "application-unrelated-editor", []string{"application.update", "project.update", access.PermissionProjectResourceMove})
	// 只保留与本用例无关的角色，确保不是分配权限在放行。
	if err := f.deps.Access.SetUserRoles(context.Background(), f.user.ID, []string{role}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		response := deliveryVariableProjectRequest(t, f, f.cookie, method, "/applications/"+applicationID+"/project-assignments", source,
			map[string]any{"project_ids": []string{f.project.ID}, "revision": before.Revision})
		if response.Code != http.StatusForbidden {
			t.Fatalf("修改和移动权限不能替代应用分配：method=%s status=%d body=%s", method, response.Code, response.Body.String())
		}
	}
	var count int64
	if err := f.db.Model(&model.ApplicationProjectAssignment{}).Where("application_id = ?", applicationID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("权限拒绝后不能新增关联：%d %v", count, err)
	}
}

func TestApplicationAssignmentsHTTPAuditFailureRollsBack(t *testing.T) {
	f, _, source, applicationID := applicationAssignmentHTTPFixture(t)
	before := applicationAssignmentHTTPGet(t, f, source, applicationID)
	const callback = "test:application-assignment-audit-failure"
	if err := f.db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if row, ok := tx.Statement.Dest.(*model.AuditLog); ok && row.Action == access.PermissionApplicationAssign && row.Result == model.AuditSucceeded {
			tx.AddError(errors.New("内部审计写入故障"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Create().Remove(callback) })
	response := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPut, "/applications/"+applicationID+"/project-assignments", source,
		map[string]any{"project_ids": []string{f.project.ID}, "revision": before.Revision})
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "内部审计") {
		t.Fatalf("审计失败须返回安全错误：%d %s", response.Code, response.Body.String())
	}
	after := applicationAssignmentHTTPGet(t, f, source, applicationID)
	if after.Revision != before.Revision || len(after.AssignedProjectIDs) != 0 {
		t.Fatalf("审计失败未回滚关联与版本：%+v", after)
	}
}
