package identity

import (
	"context"
	"errors"
	"slices"
	"testing"

	"edo/internal/access"
	"edo/internal/database"
)

func TestProvisionedUserGetsDepartmentProjectsOnFirstLogin(t *testing.T) {
	service, db, closeTest := newIdentityTestService(t)
	defer closeTest()
	ctx := t.Context()
	admin := identityTestAdmin(t, service)
	permissions, err := access.NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	role, err := permissions.CreateRole(ctx, access.RoleInput{Name: "provisioned-reader", DisplayName: "自动开户只读", Permissions: []string{"delivery_variable.read"}})
	if err != nil {
		t.Fatal(err)
	}
	project, err := permissions.CreateProject(ctx, admin, "自动开户部门项目", "", admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	if err := permissions.SetProjectDepartment(ctx, admin, project.ID, database.DefaultDepartmentID, true); err != nil {
		t.Fatal(err)
	}
	var synced []string
	service.ConfigureProvisioningSync(func(userID string) error {
		synced = append(synced, userID)
		return permissions.SyncProvisionedUser(userID)
	})
	input := emailTestInput()
	input.DefaultRoleID = role.ID
	provider, err := service.CreateAs(ctx, admin, input)
	if err != nil {
		t.Fatal(err)
	}
	// 仅替换发送端，使用独立数据库和测试缓存走开户、绑定角色及创建会话流程。
	const address = "new-project-reader@example.com"
	var code string
	service.sendEmail = func(_ context.Context, _ EmailSettings, _, value string) error {
		code = value
		return nil
	}
	if err := service.SendEmailCode(ctx, provider.ID, address, "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	login, err := service.LoginEmail(ctx, provider.ID, address, code, "192.0.2.1")
	if err != nil || login.User == nil || login.Token == "" {
		t.Fatalf("首次登录未能创建用户和会话 %v", err)
	}
	user := login.User
	projects, err := permissions.Projects(ctx, user)
	if err != nil || len(projects) != 1 || projects[0].ID != project.ID {
		t.Fatalf("未立即取得直属部门的普通项目 %v", err)
	}
	projectCtx := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: user.ID, DepartmentID: project.DepartmentID, ProjectID: project.ID})
	grants, err := permissions.CurrentUserPermissions(projectCtx, user)
	if err != nil || !slices.Contains(grants, "delivery_variable.read") || slices.Contains(grants, "delivery_variable.update") {
		t.Fatalf("首次登录的默认角色未按项目生效 %v %v", grants, err)
	}
	again, err := service.resolveUser(ctx, &provider.IdentityProvider, Profile{Subject: address, Username: user.Username})
	if err != nil || again.ID != user.ID || !slices.Equal(synced, []string{user.ID}) {
		t.Fatalf("已有身份不应重复刷新授权 %v %v", synced, err)
	}
	if err := permissions.SetProjectDepartment(ctx, admin, project.ID, database.DefaultDepartmentID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := permissions.ResolveProject(ctx, user, project.ID); !errors.Is(err, access.ErrProjectNotFound) {
		t.Fatalf("撤销后自动开户用户仍可访问部门项目 %v", err)
	}
}

func TestProvisioningSyncFailureDoesNotReturnUser(t *testing.T) {
	service, _, closeTest := newIdentityTestService(t)
	defer closeTest()
	ctx := t.Context()
	provider, err := service.CreateAs(ctx, identityTestAdmin(t, service), delegatedOAuthInput("sync_failure", ""))
	if err != nil {
		t.Fatal(err)
	}
	service.ConfigureProvisioningSync(func(string) error { return errors.New("合成同步异常") })
	user, err := service.resolveUser(ctx, &provider.IdentityProvider, Profile{Subject: "synthetic", Username: "new-user"})
	if user != nil || err != ErrExternalLogin {
		t.Fatalf("授权同步失败时不应返回可登录用户或内部错误 %v", err)
	}
}
