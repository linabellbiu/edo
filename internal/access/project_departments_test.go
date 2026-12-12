package access

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestProjectDepartmentManagerAndStalePolicy(t *testing.T) {
	ctx := t.Context()
	db := testutil.NewDatabase(t)
	team := model.Department{ID: uuid.NewString(), Name: "多人协作"}
	admin := model.User{ID: uuid.NewString(), Username: "root-qa", IsSuperuser: true}
	operator := model.User{ID: uuid.NewString(), Username: "project-manager"}
	member := model.User{ID: uuid.NewString(), Username: "project-contributor", DepartmentID: team.ID}
	project := model.Project{ID: uuid.NewString(), Name: "跨部门协作", DepartmentID: database.DefaultDepartmentID, IsActive: true}
	for _, row := range []any{&team, &admin, &operator, &member, &project,
		&model.UserPermission{UserID: operator.ID, Permission: "project.member.update", Effect: model.PermissionAllow},
		&model.UserPermission{UserID: member.ID, Permission: "project.member.update", Effect: model.PermissionAllow},
		&model.UserPermission{UserID: member.ID, Permission: "application.read", Effect: model.PermissionAllow},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectDepartment(ctx, &operator, project.ID, team.ID, true); err != nil {
		t.Fatal(err)
	}
	stale, err := NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	// 一名跨部门项目管理员是全项目唯一的有效管理员，不能被普通管理员整部门移出。
	if err := s.SetProjectDepartment(ctx, &operator, project.ID, team.ID, false); !errors.Is(err, ErrProjectLastOwner) {
		t.Fatalf("没有保护最后一名管理员 %v", err)
	}
	if _, err := s.ProjectAuthorization(ctx, &member, project.ID); err != nil {
		t.Fatalf("未按继承关系核对授权管理访问 %v", err)
	}
	if err := s.AddProjectMember(ctx, &admin, project.ID, operator.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectDepartment(ctx, &operator, project.ID, team.ID, false); err != nil {
		t.Fatal(err)
	}
	scope := projectContext(ctx, &member, &project)
	if ok, err := stale.HasCasbinPermission(scope, &member, "application.read"); err != nil || !ok {
		t.Fatalf("未建立另一个实例上的旧策略 %v", err)
	}
	if ok, err := stale.HasPermission(scope, &member, "application.read"); err != nil || ok {
		t.Fatalf("旧策略保留了已撤销的部门授权 %v", err)
	}
	if err := s.SetDepartmentProjects(ctx, &admin, team.ID, []string{}, []string{" "}); !errors.Is(err, ErrProjectDepartment) {
		t.Fatalf("错误的项目标识应拒绝保存 %v", err)
	}
}

func TestProjectDepartmentDeletionRestoresDefaultAccess(t *testing.T) {
	ctx := t.Context()
	db := testutil.NewDatabase(t)
	admin := model.User{ID: uuid.NewString(), Username: "delete-admin", IsSuperuser: true}
	member := model.User{ID: uuid.NewString(), Username: "delete-member"}
	for _, row := range []any{&admin, &member, &model.UserPermission{UserID: member.ID, Permission: "application.read", Effect: model.PermissionAllow}} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, &admin, "待删除的部门项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectDepartment(ctx, &admin, project.ID, member.DepartmentID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(ctx, &admin, project.ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&model.ProjectDepartment{}).Where("project_id = ?", project.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("项目删除后部门关系仍在 %v", err)
	}
	fallback, err := s.ResolveProject(ctx, &member, database.GlobalDefaultProjectID())
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.HasPermission(projectContext(ctx, &member, fallback), &member, "application.read"); err != nil || !ok {
		t.Fatalf("项目删除后未恢复默认项目中的既有角色权限 %v", err)
	}
}
