package infrastructure

import (
	"context"
	"errors"
	"testing"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"github.com/google/uuid"
)

func TestGlobalDefaultCandidatesUseActualDepartmentAndKeepIndependentGrants(t *testing.T) {
	f := newFixture(t)
	department := model.Department{ID: uuid.NewString(), Name: "合成默认兜底部门", IsActive: true}
	user := model.User{ID: uuid.NewString(), Username: "global_fallback_user", DepartmentID: department.ID, IsActive: true}
	host := model.Host{ID: uuid.NewString(), Name: "合成其他部门主机", DepartmentID: department.ID, IsActive: true}
	cluster := model.KubernetesCluster{ID: uuid.NewString(), Name: "合成其他部门集群", DepartmentID: department.ID, IsActive: true}
	endpoint := model.DockerEndpoint{ID: uuid.NewString(), Name: "合成连接", HostID: host.ID, DepartmentID: department.ID, IsActive: true}
	role := model.Role{ID: uuid.NewString(), Name: "global_fallback_role", DisplayName: "合成基础设施角色"}
	for _, row := range []any{&department, &user, &host, &cluster, &endpoint, &role, &model.UserRole{UserID: user.ID, RoleID: role.ID}, &model.UserRole{UserID: f.member.ID, RoleID: role.ID}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, permission := range []string{"deployment.read", access.PermissionProjectResourceRead, access.PermissionProjectResourceAssign, access.PermissionClusterUpdate} {
		if err := f.db.Create(&model.RolePermission{RoleID: role.ID, Permission: permission}).Error; err != nil {
			t.Fatal(err)
		}
	}
	permissions, err := access.NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	f.service = New(f.db, permissions, nil, "test-preview-signing-key")
	f.project = database.GlobalDefaultProjectID()
	f.ctx = database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.actor.ID, DepartmentID: f.actor.DepartmentID, ProjectID: f.project, AllDepartments: true})
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, ProjectID: f.project})
	check := func() {
		t.Helper()
		result, e := f.service.Candidates(ctx, &user)
		if e != nil || len(result.Hosts) != 1 || result.Hosts[0].ID != host.ID || len(result.Clusters) != 1 || result.Clusters[0].ID != cluster.ID || len(result.Endpoints) != 1 || result.Endpoints[0].ID != endpoint.ID {
			t.Fatalf("默认候选跨部门或消失: %+v %v", result, e)
		}
	}
	check()
	f.save(t, []string{f.host.ID, host.ID}, []ClusterInput{{ID: cluster.ID, Namespaces: []string{"team"}}})
	check()
	if err := RequireHost(f.db, ctx, f.project, user.ID, host.ID); err != nil {
		t.Fatal(err)
	}
	if err := RequireHost(f.db, ctx, f.project, user.ID, f.host.ID); !errors.Is(err, ErrDenied) {
		t.Fatalf("默认项目授权越过部门: %v", err)
	}
	if err := RequireCluster(f.db, ctx, f.project, user.ID, cluster.ID, "other"); !errors.Is(err, ErrDenied) {
		t.Fatalf("命名空间授权失效: %v", err)
	}
	if err := RequireCluster(f.db, ctx, f.project, user.ID, cluster.ID, "team"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Get(ctx, f.project, &user); !errors.Is(err, ErrForbidden) {
		t.Fatalf("普通兜底用户管理全局授权: %v", err)
	}
	ownerCtx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: f.member.ID, DepartmentID: f.member.DepartmentID, ProjectID: f.project})
	if _, err := f.service.Get(ownerCtx, f.project, &f.member); !errors.Is(err, ErrForbidden) {
		t.Fatalf("旧归属部门可管理全局授权: %v", err)
	}
	if _, err := f.service.Candidates(ownerCtx, &f.member); !errors.Is(err, ErrForbidden) {
		t.Fatalf("普通成员仍能进入默认: %v", err)
	}
	f.save(t, nil, nil)
	result, err := f.service.Candidates(ctx, &user)
	if err != nil || len(result.Hosts) != 0 || len(result.Clusters) != 0 || len(result.Endpoints) != 0 {
		t.Fatalf("空独立授权回退到全部门: %+v %v", result, err)
	}
}
