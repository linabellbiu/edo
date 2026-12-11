package applicationassignment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
)

func setIndependentAssignmentRole(t *testing.T, f *fixture, projectID, userID, roleID string, deny []string) {
	t.Helper()
	preview, err := f.access.ProjectAuthorization(t.Context(), f.admin, projectID)
	if err != nil {
		t.Fatal(err)
	}
	for index := range preview.Members {
		member := &preview.Members[index]
		member.RoleIDs = []string{}
		member.Allow = []string{}
		member.Deny = []string{}
		if member.UserID == userID {
			if roleID != "" {
				member.RoleIDs = []string{roleID}
			}
			member.Deny = deny
		}
	}
	if _, err := f.access.SetProjectAuthorization(t.Context(), f.admin, projectID, access.ProjectAuthorizationInput{Revision: preview.Revision, Members: preview.Members}); err != nil {
		t.Fatal(err)
	}
}

func TestAssignmentsIndependentProjectRolesAndSingleConnection(t *testing.T) {
	f := newOwnerFixture(t, true)
	pool, err := f.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	role, err := f.access.CreateRole(t.Context(), access.RoleInput{Name: "independent_assigner", DisplayName: "项目应用分配", Permissions: []string{access.PermissionApplicationAssign}})
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.access.CreateUser(t.Context(), "pure_project_assigner", "项目分配员", "password", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.app.ProjectID, f.target.ID} {
		if err := f.access.AddProjectMember(t.Context(), f.admin, id, user.ID); err != nil {
			t.Fatal(err)
		}
		setIndependentAssignmentRole(t, f, id, user.ID, role.ID, nil)
	}
	base, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx := database.WithDepartmentScope(base, database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: f.app.ProjectID})
	before, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil {
		t.Fatalf("纯项目角色或单连接读取失败: %v", err)
	}
	index := slices.IndexFunc(before.Projects, func(p Project) bool { return p.ID == f.target.ID })
	if index < 0 || !before.Projects[index].Assignable {
		t.Fatalf("纯项目角色目标不在可分配目录: %+v", before.Projects)
	}
	assigned, _, err := f.service.Set(ctx, f.app.ID, user, Input{Revision: before.Revision, ProjectIDs: []string{f.target.ID}, Audit: auditOK})
	if err != nil || len(assigned.AssignedProjectIDs) != 1 {
		t.Fatalf("纯项目角色不能分配目标或发生单连接阻塞: %+v %v", assigned, err)
	}
	// 全局角色仍然持有相同能力，也不能覆盖独立目标撤权。
	if err := f.access.SetUserRoles(t.Context(), user.ID, []string{role.ID}); err != nil {
		t.Fatal(err)
	}
	setIndependentAssignmentRole(t, f, f.target.ID, user.ID, "", nil)
	after, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil {
		t.Fatal(err)
	}
	index = slices.IndexFunc(after.Projects, func(p Project) bool { return p.ID == f.target.ID })
	if index < 0 || after.Projects[index].Assignable {
		t.Fatalf("全局角色扩大独立目标: %+v", after.Projects)
	}
	cleared, _, err := f.service.Set(ctx, f.app.ID, user, Input{Revision: after.Revision, ProjectIDs: []string{}, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.service.Set(ctx, f.app.ID, user, Input{Revision: cleared.Revision, ProjectIDs: []string{f.target.ID}, Audit: auditOK})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("旧全局角色仍可新增分配: %v", err)
	}
	// 项目拒绝和全局个人拒绝分别保留硬限制。
	setIndependentAssignmentRole(t, f, f.target.ID, user.ID, role.ID, []string{access.PermissionApplicationAssign})
	denied, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(denied.Projects, func(p Project) bool { return p.ID == f.target.ID && p.Assignable }) {
		t.Fatal("项目deny没有收紧候选")
	}
	setIndependentAssignmentRole(t, f, f.target.ID, user.ID, role.ID, nil)
	if err := f.access.SetUserPermissions(t.Context(), user.ID, access.UserPermissionOverrides{Deny: []string{access.PermissionApplicationAssign}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Get(ctx, f.app.ID, user); !errors.Is(err, ErrForbidden) {
		t.Fatalf("个人全局deny未阻止项目角色: %v", err)
	}
}

func TestAssignmentsIndependentCandidateReadsAreBatched(t *testing.T) {
	f := newOwnerFixture(t, true)
	role, err := f.access.CreateRole(t.Context(), access.RoleInput{Name: "batched_project_assigner", DisplayName: "项目分配", Permissions: []string{access.PermissionApplicationAssign}})
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.access.CreateUser(t.Context(), "batch_project_assigner", "批量分配员", "password", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.app.ProjectID, f.target.ID} {
		if err := f.access.AddProjectMember(t.Context(), f.admin, id, user.ID); err != nil {
			t.Fatal(err)
		}
		setIndependentAssignmentRole(t, f, id, user.ID, role.ID, nil)
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: f.app.ProjectID})
	reads := 0
	const callback = "test:assignment_batch_reads"
	counter := func(*gorm.DB) { reads++ }
	if err := f.db.Callback().Query().Before("gorm:query").Register(callback, counter); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Callback().Row().Before("gorm:row").Register(callback, counter); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Callback().Query().Remove(callback); f.db.Callback().Row().Remove(callback) })
	if _, err := f.service.Get(ctx, f.app.ID, user); err != nil {
		t.Fatal(err)
	}
	baseline := reads
	for index := range 6 {
		project, err := f.access.CreateProject(t.Context(), f.admin, fmt.Sprintf("批量分配项目%d", index), "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.access.AddProjectMember(t.Context(), f.admin, project.ID, user.ID); err != nil {
			t.Fatal(err)
		}
		setIndependentAssignmentRole(t, f, project.ID, user.ID, role.ID, nil)
	}
	reads = 0
	result, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Projects) != 7 || reads != baseline {
		t.Fatalf("候选目录发生N+1或漏项目: projects=%d reads=%d baseline=%d", len(result.Projects), reads, baseline)
	}
}
