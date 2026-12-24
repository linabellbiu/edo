package pipeline

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestAssignedApplicationVisibilityDoesNotExpandProjectRuns(t *testing.T) {
	db := testutil.NewDatabase(t)
	service := NewService(db, nil, nil)
	department := model.Department{ID: "visibility-target-department", Name: "目标部门", IsActive: true}
	target := model.Project{ID: "visibility-target-project", DepartmentID: department.ID, Name: "目标项目", IsActive: true}
	actor := model.User{ID: "visibility-target-member", Username: "visibility_target_member", DepartmentID: department.ID, IsActive: true}
	role := model.Role{ID: "visibility-target-role", Name: "visibility_target_role", DisplayName: "协作查看"}
	for _, row := range []any{&department, &target, &actor, &role,
		&model.UserRole{UserID: actor.ID, RoleID: role.ID}, &model.ProjectMember{ProjectID: target.ID, UserID: actor.ID},
		&model.RolePermission{RoleID: role.ID, Permission: "application.read"},
		&model.RolePermission{RoleID: role.ID, Permission: "pipeline_run.read"},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ownerProject := database.DefaultProjectID(database.DefaultDepartmentID)
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: actor.ID, DepartmentID: department.ID, ProjectID: target.ID})
	addRun := func(label, projectID, departmentID string, assigned bool) string {
		t.Helper()
		repo := model.GitRepository{ID: "repository-" + label, Name: "repository-" + label, ProjectID: projectID, DepartmentID: departmentID}
		app := model.Application{ID: "application-" + label, Name: "application-" + label, RepositoryID: repo.ID, ProjectID: projectID, DepartmentID: departmentID, IsActive: true}
		run := model.PipelineRun{ID: "run-" + label, ApplicationID: app.ID, WorkflowID: "workflow-" + label, ProjectID: projectID, DepartmentID: departmentID, Status: model.PipelineRunSucceeded}
		for _, row := range []any{&repo, &app, &run} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		if assigned {
			relation := model.ApplicationProjectAssignment{ID: "assignment-" + label, ApplicationID: app.ID, TargetProjectID: target.ID, CreatedBy: "owner"}
			if err := db.Create(&relation).Error; err != nil {
				t.Fatal(err)
			}
		}
		return run.ID
	}

	_ = addRun("assigned-one", ownerProject, database.DefaultDepartmentID, true)
	_ = addRun("hidden-one", ownerProject, database.DefaultDepartmentID, false)
	second := addRun("owned-one", target.ID, department.ID, false)
	_ = addRun("assigned-two", ownerProject, database.DefaultDepartmentID, true)
	_ = addRun("hidden-two", ownerProject, database.DefaultDepartmentID, false)
	fourth := addRun("owned-two", target.ID, department.ID, false)
	for page, want := range [][]string{{fourth}, {second}, {}} {
		result, err := service.QueryAccessibleRuns(ctx, RunQueryOptions{Page: page + 1, PageSize: 1, StatusGroup: "finished"})
		ids := make([]string, 0, len(result.Runs))
		for _, row := range result.Runs {
			ids = append(ids, row.ID)
			if row.ProjectID != row.Application.ProjectID || row.Application.AccessProjectID != target.ID || row.Application.IsShared != (row.ProjectID != target.ID) {
				t.Fatalf("分页结果改写真实项目或访问身份: %+v", row)
			}
		}
		if err != nil || result.Total != 2 || result.Page != page+1 || !slices.Equal(ids, want) {
			t.Fatalf("分页只能统计当前项目的运行: page=%d total=%d got=%v want=%v err=%v", page+1, result.Total, ids, want, err)
		}
	}
	if result, err := service.QueryAccessibleRuns(ctx, RunQueryOptions{ApplicationID: "application-hidden-two"}); err != nil || result.Total != 0 || len(result.Runs) != 0 {
		t.Fatalf("通过筛选参数可读取未分配的运行: %v", err)
	}
	if latest, err := service.LatestAccessibleWorkflowRuns(ctx); err != nil || len(latest) != 2 {
		t.Fatalf("各流水线最新状态应覆盖准确的可见应用: count=%d err=%v", len(latest), err)
	}

	if result, err := service.QueryAccessibleRuns(ctx, RunQueryOptions{ApplicationID: "application-assigned-one"}); err != nil || result.Total != 0 {
		t.Fatalf("分配应用不得带出来源运行: %+v %v", result, err)
	}
	var queries int
	const callback = "test:count_shared_application_queries"
	if err := db.Callback().Query().After("gorm:query").Register(callback, func(_ *gorm.DB) { queries++ }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
	queryCounts := func(want, wantRuns int) (applications, runs int) {
		t.Helper()
		queries = 0
		if rows, err := service.ListAccessibleApplications(ctx); err != nil || len(rows) != want {
			t.Fatalf("应用可见列表数量错误: got=%d want=%d err=%v", len(rows), want, err)
		}
		applications = queries
		queries = 0
		if result, err := service.QueryAccessibleRuns(ctx, RunQueryOptions{PageSize: 50}); err != nil || result.Total != int64(wantRuns) || len(result.Runs) != wantRuns {
			t.Fatalf("运行可见列表数量错误: got=%d want=%d err=%v", result.Total, wantRuns, err)
		}
		return applications, queries
	}
	fewAppQueries, fewRunQueries := queryCounts(4, 2)
	for index := range 12 {
		_ = addRun(fmt.Sprintf("assigned-extra-%d", index), ownerProject, database.DefaultDepartmentID, true)
	}
	manyAppQueries, manyRunQueries := queryCounts(16, 2)
	if manyAppQueries != fewAppQueries || manyRunQueries != fewRunQueries {
		t.Fatalf("查询次数随分配应用数增长: applications=%d/%d runs=%d/%d", fewAppQueries, manyAppQueries, fewRunQueries, manyRunQueries)
	}
	// 离开普通项目后，默认项目只展示本部门的分配，超管只在默认项目内跨部门查看。
	if err := db.Where("user_id = ? AND project_id = ?", actor.ID, target.ID).Delete(&model.ProjectMember{}).Error; err != nil {
		t.Fatal(err)
	}
	defaultID := database.GlobalDefaultProjectID()
	if err := db.Create(&model.ApplicationProjectAssignment{ID: "assignment-default", ApplicationID: "application-owned-one", TargetProjectID: defaultID, CreatedBy: "owner"}).Error; err != nil {
		t.Fatal(err)
	}
	ctx = database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, DepartmentID: department.ID, ProjectID: defaultID})
	queryCounts(1, 0)
	if err := db.Model(&actor).UpdateColumn("is_superuser", true).Error; err != nil {
		t.Fatal(err)
	}
	ctx = database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: actor.ID, DepartmentID: database.DefaultDepartmentID, ProjectID: defaultID, AllDepartments: true})
	queryCounts(17, 16)
}
