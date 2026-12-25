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

func TestAssignmentsAccountRoleAndMembershipWithSingleConnection(t *testing.T) {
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
	user, err := f.access.CreateUser(t.Context(), "pure_project_assigner", "项目分配员", "password", []string{role.Role.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.app.ProjectID, f.target.ID} {
		if err := f.access.AddProjectMember(t.Context(), f.admin, id, user.ID); err != nil {
			t.Fatal(err)
		}
	}
	base, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx := database.WithDepartmentScope(base, database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: f.app.ProjectID})
	before, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil {
		t.Fatalf("账号角色或单连接读取失败: %v", err)
	}
	index := slices.IndexFunc(before.Projects, func(p Project) bool { return p.ID == f.target.ID })
	if index < 0 || !before.Projects[index].Assignable {
		t.Fatalf("账号角色目标不在可分配目录: %+v", before.Projects)
	}
	assigned, _, err := f.service.Set(ctx, f.app.ID, user, Input{Revision: before.Revision, ProjectIDs: []string{f.target.ID}, Audit: auditOK})
	if err != nil || len(assigned.AssignedProjectIDs) != 1 {
		t.Fatalf("账号角色不能分配目标或发生单连接阻塞: %+v %v", assigned, err)
	}

	if err := f.access.RemoveProjectMember(t.Context(), f.admin, f.target.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	after, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil {
		t.Fatal(err)
	}
	index = slices.IndexFunc(after.Projects, func(p Project) bool { return p.ID == f.target.ID })
	if index < 0 || after.Projects[index].Assignable {
		t.Fatalf("账号角色越过成员范围: %+v", after.Projects)
	}
	cleared, _, err := f.service.Set(ctx, f.app.ID, user, Input{Revision: after.Revision, ProjectIDs: []string{}, Audit: auditOK})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.service.Set(ctx, f.app.ID, user, Input{Revision: cleared.Revision, ProjectIDs: []string{f.target.ID}, Audit: auditOK})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("旧全局角色仍可新增分配: %v", err)
	}

	if err := f.access.AddProjectMember(t.Context(), f.admin, f.target.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := f.service.Get(ctx, f.app.ID, user)
	if err != nil || !slices.ContainsFunc(restored.Projects, func(p Project) bool { return p.ID == f.target.ID && p.Assignable }) {
		t.Fatal("重新加入后未恢复分配范围", err)
	}
	if err := f.access.SetUserPermissions(t.Context(), user.ID, access.UserPermissionOverrides{Deny: []string{access.PermissionApplicationAssign}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Get(ctx, f.app.ID, user); !errors.Is(err, ErrForbidden) {
		t.Fatalf("个人拒绝未阻止账号角色: %v", err)
	}
}

func TestAssignmentsCandidateReadsAreBatched(t *testing.T) {
	f := newOwnerFixture(t, true)
	role, err := f.access.CreateRole(t.Context(), access.RoleInput{Name: "batched_project_assigner", DisplayName: "项目分配", Permissions: []string{access.PermissionApplicationAssign}})
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.access.CreateUser(t.Context(), "batch_project_assigner", "批量分配员", "password", []string{role.Role.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.app.ProjectID, f.target.ID} {
		if err := f.access.AddProjectMember(t.Context(), f.admin, id, user.ID); err != nil {
			t.Fatal(err)
		}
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
