package access

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/model"
)

func TestUserPasswordScopeAndDirectoryBatch(t *testing.T) {
	f := newCurrentPermissionFixture(t)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.user.ID, DepartmentID: f.user.DepartmentID})
	add := func(row any) {
		t.Helper()
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	add(&model.UserPermission{UserID: f.user.ID, Permission: PermissionUserPasswordReset, Effect: model.PermissionAllow})
	var users []model.User
	for _, name := range []string{"same-scope", "other-project", "higher-grants"} {
		user, err := f.service.CreateUser(t.Context(), name, name, uuid.NewString(), nil)
		if err != nil {
			t.Fatal(err)
		}
		users = append(users, *user)
	}
	for _, id := range []string{users[0].ID, users[2].ID} {
		add(&model.ProjectMember{UserID: id, ProjectID: f.project.ID})
	}
	add(&model.UserPermission{UserID: users[2].ID, Permission: "application.execute", Effect: model.PermissionAllow})
	if err := f.service.enforcer.LoadPolicy(); err != nil {
		t.Fatal(err)
	}
	pool, err := f.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	counter := &platformPermissionQueryCounter{DB: pool}
	f.db.ConnPool, f.db.Statement.ConnPool = counter, counter
	read := func(page []model.User) (map[string]*UserDirectoryEntry, int64) {
		t.Helper()
		counter.queries.Store(0)
		rows, err := f.service.UserDirectoryAccess(ctx, f.user, page)
		if err != nil {
			t.Fatal(err)
		}
		return rows, counter.queries.Load()
	}
	_, one := read(users[:1])
	rows, many := read(append(users, users[0]))
	if one == 0 || one != many || len(rows) != len(users) {
		t.Fatalf("用户目录未按页批量查询: 单行=%d 多行=%d 返回=%d", one, many, len(rows))
	}
	if !rows[users[0].ID].CanResetPassword || rows[users[1].ID].CanResetPassword || rows[users[2].ID].CanResetPassword ||
		!slices.Equal(rows[users[0].ID].ProjectIDs, []string{f.project.ID}) || !slices.Equal(rows[users[2].ID].Overrides.Allow, []string{"application.execute"}) {
		t.Fatal("用户项目或继承权限在批量加载中混淆")
	}
	// 改为独立授权后，全局允许不再继承。只有取得对应项目例外的人能执行项目操作。
	add(&model.ProjectAuthorization{ID: uuid.NewString(), ProjectID: f.project.ID, Revision: uuid.NewString()})
	add(&model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: f.project.ID, UserID: users[0].ID, Permission: "application.execute", Effect: model.PermissionAllow})
	rows, _ = read(users)
	if rows[users[0].ID].CanResetPassword || !rows[users[2].ID].CanResetPassword {
		t.Fatal("改密范围未区分项目独立授权和全局允许")
	}
	for _, target := range users[:2] {
		err := f.service.ResetUserPassword(ctx, f.user, target.ID, uuid.NewString(), audit.RecordInput{})
		if !errors.Is(err, ErrUserPasswordDenied) {
			t.Fatalf("写入时未阻止超出项目范围的改密: %v", err)
		}
	}
}
