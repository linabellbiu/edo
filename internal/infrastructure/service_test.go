package infrastructure

import (
	"context"
	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"testing"
)

type fixture struct {
	db            *gorm.DB
	service       *Service
	permissions   *access.Service
	actor, member model.User
	project       string
	ctx           context.Context
	host          model.Host
	cluster       model.KubernetesCluster
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testutil.NewDatabase(t)
	testutil.CreateAdmin(t, db)
	permissions, e := access.NewService(db)
	if e != nil {
		t.Fatal(e)
	}
	f := &fixture{db: db, permissions: permissions}
	if e = db.First(&f.actor, "username = ?", "admin").Error; e != nil {
		t.Fatal(e)
	}
	project := model.Project{ID: uuid.NewString(), DepartmentID: f.actor.DepartmentID, Name: "合成普通项目", IsActive: true}
	if e = db.Create(&project).Error; e != nil {
		t.Fatal(e)
	}
	f.project = project.ID
	f.ctx = database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.actor.ID, DepartmentID: f.actor.DepartmentID, ProjectID: f.project, AllDepartments: true})
	f.service = New(db, permissions, nil, "test-preview-signing-key")
	f.host = model.Host{ID: uuid.NewString(), Name: "精确主机", DepartmentID: f.actor.DepartmentID, IsActive: true, Mode: model.HostModeSSH}
	f.cluster = model.KubernetesCluster{ID: uuid.NewString(), Name: "精确集群", DepartmentID: f.actor.DepartmentID, IsActive: true}
	f.member = model.User{ID: uuid.NewString(), Username: "deploy_member", DepartmentID: f.actor.DepartmentID, IsActive: true}
	for _, v := range []any{&f.host, &f.cluster, &f.member, &model.ProjectMember{ProjectID: f.project, UserID: f.member.ID}} {
		if e = db.Create(v).Error; e != nil {
			t.Fatal(e)
		}
	}
	return f
}
func (f *fixture) preview(t *testing.T) Catalog {
	t.Helper()
	v, e := f.service.Get(f.ctx, f.project, &f.actor)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func auditOK(*gorm.DB, Catalog, Input) error { return nil }
func (f *fixture) save(t *testing.T, hosts []string, clusters []ClusterInput) {
	t.Helper()
	p := f.preview(t)
	if e := f.service.Put(f.ctx, f.project, &f.actor, Input{Revision: p.Revision, Hosts: hosts, Clusters: clusters}, auditOK); e != nil {
		t.Fatal(e)
	}
}
func TestInfrastructureInheritedAndIndependentDefaultDeny(t *testing.T) {
	f := newFixture(t)
	before := f.preview(t)
	if before.Mode != "inherited" {
		t.Fatal(before)
	}
	if e := RequireTarget(f.db, f.ctx, model.DeploymentTarget{ProjectID: f.project, Platform: model.DeploymentSSH, HostID: f.host.ID}, f.member.ID); e != nil {
		t.Fatal(e)
	}
	f.save(t, nil, nil)
	if e := RequireHost(f.db, f.ctx, f.project, f.member.ID, f.host.ID); !errors.Is(e, ErrDenied) {
		t.Fatalf("空授权没有拒绝: %v", e)
	}
	if e := RequireCluster(f.db, f.ctx, f.project, f.member.ID, f.cluster.ID, "default"); !errors.Is(e, ErrDenied) {
		t.Fatalf("空集群授权没有拒绝: %v", e)
	}
	if e := RequireHost(f.db, f.ctx, f.project, f.actor.ID, f.host.ID); e != nil {
		t.Fatalf("当前超管被限制: %v", e)
	}
	if e := f.db.Model(&model.User{}).Where("uuid = ?", f.actor.ID).Update("is_superuser", false).Error; e != nil {
		t.Fatal(e)
	}
	if e := RequireHost(f.db, f.ctx, f.project, f.actor.ID, f.host.ID); !errors.Is(e, ErrDenied) {
		t.Fatalf("旧超管身份绕过: %v", e)
	}
}
func TestInfrastructureProjectsNamespacesAndFreshRevocation(t *testing.T) {
	f := newFixture(t)
	f.save(t, []string{f.host.ID}, []ClusterInput{{ID: f.cluster.ID, Namespaces: []string{"team-a", "team-b"}}})
	if e := RequireTarget(f.db, f.ctx, model.DeploymentTarget{ProjectID: f.project, Platform: model.DeploymentSSH, HostIDs: []string{f.host.ID, f.host.ID}}, f.member.ID); e != nil {
		t.Fatal(e)
	}
	for _, ns := range []string{"team-a", "team-b"} {
		if e := RequireCluster(f.db, f.ctx, f.project, f.member.ID, f.cluster.ID, ns); e != nil {
			t.Fatal(e)
		}
	}
	for _, ns := range []string{"", "team", "team-a-other", "kube-system"} {
		if e := RequireCluster(f.db, f.ctx, f.project, f.member.ID, f.cluster.ID, ns); !errors.Is(e, ErrDenied) {
			t.Fatalf("命名空间越界 %q: %v", ns, e)
		}
	}
	other := model.Project{ID: uuid.NewString(), DepartmentID: f.actor.DepartmentID, Name: "同部门独立项目", IsActive: true}
	if e := f.db.Create(&other).Error; e != nil {
		t.Fatal(e)
	}
	if e := f.db.Create(&model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: other.ID, Revision: 1, UpdatedBy: f.actor.ID}).Error; e != nil {
		t.Fatal(e)
	}
	if e := RequireHost(f.db, f.ctx, other.ID, f.member.ID, f.host.ID); !errors.Is(e, ErrDenied) {
		t.Fatalf("另一项目复用grant: %v", e)
	}
	if e := f.db.Where("project_id = ?", f.project).Delete(&model.ProjectInfrastructureHostGrant{}).Error; e != nil {
		t.Fatal(e)
	}
	if e := RequireHost(f.db, f.ctx, f.project, f.member.ID, f.host.ID); !errors.Is(e, ErrDenied) {
		t.Fatalf("撤权未fresh生效: %v", e)
	}
	f.save(t, nil, []ClusterInput{{ID: f.cluster.ID, AllNamespaces: true}})
	if e := RequireCluster(f.db, f.ctx, f.project, f.member.ID, f.cluster.ID, "new-namespace"); e != nil {
		t.Fatal(e)
	}
	if e := RequireCluster(f.db, f.ctx, f.project, f.member.ID, f.cluster.ID, ""); !errors.Is(e, ErrDenied) {
		t.Fatal("空namespace绕过集群级权限")
	}
}
func TestInfrastructurePreviewRevisionResourceMembershipAndAudit(t *testing.T) {
	for _, change := range []string{"伪造签名", "跨项目签名", "资源版本", "成员变化", "已保存授权", "审计失败"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			p := f.preview(t)
			input := Input{Revision: p.Revision, Hosts: []string{f.host.ID}}
			audit := auditOK
			want := ErrConflict
			switch change {
			case "伪造签名":
				input.Revision = string(make([]byte, 64))
			case "跨项目签名":
				other := model.Project{ID: uuid.NewString(), Name: "另一项目", DepartmentID: f.actor.DepartmentID, IsActive: true}
				if e := f.db.Create(&other).Error; e != nil {
					t.Fatal(e)
				}
				f.project = other.ID
			case "资源版本":
				if e := f.db.Model(&f.host).Update("name", "已变更的主机").Error; e != nil {
					t.Fatal(e)
				}
			case "成员变化":
				if e := f.db.Where("project_id = ? AND user_id = ?", f.project, f.member.ID).Delete(&model.ProjectMember{}).Error; e != nil {
					t.Fatal(e)
				}
			case "已保存授权":
				f.save(t, nil, nil)
			case "审计失败":
				audit = func(*gorm.DB, Catalog, Input) error { return errors.New("审计存储失败") }
				want = ErrUnavailable
			}
			if e := f.service.Put(f.ctx, f.project, &f.actor, input, audit); !errors.Is(e, want) {
				t.Fatalf("预览确认未拒绝 %s: %v", change, e)
			}
			if change == "审计失败" {
				var n int64
				if e := f.db.Model(&model.ProjectInfrastructureAuthorization{}).Count(&n).Error; e != nil || n != 0 {
					t.Fatalf("审计失败未回滚: %d %v", n, e)
				}
			}
		})
	}
}
func TestInfrastructureRejectsFalseIDsCrossDepartmentAndMalformedNamespaces(t *testing.T) {
	f := newFixture(t)
	foreign := model.Host{ID: uuid.NewString(), Name: "其他部门主机", DepartmentID: uuid.NewString(), IsActive: true}
	if e := f.db.Create(&foreign).Error; e != nil {
		t.Fatal(e)
	}
	for _, input := range []Input{{Hosts: []string{uuid.NewString()}}, {Hosts: []string{foreign.ID}}, {Clusters: []ClusterInput{{ID: f.cluster.ID}}}, {Clusters: []ClusterInput{{ID: f.cluster.ID, AllNamespaces: true, Namespaces: []string{"dev"}}}}, {Clusters: []ClusterInput{{ID: f.cluster.ID, Namespaces: []string{"Bad_Namespace"}}}}, {Hosts: []string{f.host.ID, f.host.ID}}} {
		input.Revision = f.preview(t).Revision
		if e := f.service.Put(f.ctx, f.project, &f.actor, input, auditOK); !errors.Is(e, ErrInvalid) {
			t.Fatalf("非法资源或范围未拒绝: %+v %v", input, e)
		}
	}
}
func TestInfrastructureBusinessRoleCannotManageOrObtainTerminalAndCredential(t *testing.T) {
	f := newFixture(t)
	role := model.Role{ID: uuid.NewString(), Name: "deploy_only", DisplayName: "仅部署"}
	for _, v := range []any{&role, &model.UserRole{UserID: f.member.ID, RoleID: role.ID}, &model.RolePermission{RoleID: role.ID, Permission: "deployment.read"}, &model.RolePermission{RoleID: role.ID, Permission: "deployment.execute"}} {
		if e := f.db.Create(v).Error; e != nil {
			t.Fatal(e)
		}
	}
	permissions, e := access.NewService(f.db)
	if e != nil {
		t.Fatal(e)
	}
	f.service = New(f.db, permissions, nil)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.member.ID, ProjectID: f.project, DepartmentID: f.actor.DepartmentID})
	if _, e := f.service.Get(ctx, f.project, &f.member); !errors.Is(e, ErrForbidden) {
		t.Fatalf("业务角色可见部门授权池: %v", e)
	}
	f.save(t, []string{f.host.ID}, []ClusterInput{{ID: f.cluster.ID, Namespaces: []string{"dev"}}})
	candidates, e := f.service.Candidates(ctx, &f.member)
	if e != nil || len(candidates.Hosts) != 1 || len(candidates.Clusters) != 1 {
		t.Fatalf("明确候选未返回: %+v %v", candidates, e)
	}
	platform, e := access.FreshPlatformPermissions(f.db, ctx, f.member.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, code := range []string{access.PermissionClusterUpdate, access.PermissionClusterExecute, access.PermissionHostTerminalOpen, access.PermissionTerminalOpen, access.PermissionCredentialRead, access.PermissionCredentialSecretRead, access.PermissionK3sUninstall, access.PermissionProjectResourceAssign} {
		if platform.Permissions[code] {
			t.Fatalf("grant意外授予 %s", code)
		}
	}
	if e := f.db.Model(&model.User{}).Where("uuid = ?", f.member.ID).Update("is_active", false).Error; e != nil {
		t.Fatal(e)
	}
	if _, e := f.service.Candidates(ctx, &f.member); e == nil {
		t.Fatal("停用身份仍读取候选")
	}
}
func TestInfrastructureLostResourceRemainsInPreviewAndCannotExpandHostGroup(t *testing.T) {
	f := newFixture(t)
	f.save(t, []string{f.host.ID}, nil)
	if e := f.db.Model(&f.host).Update("is_active", false).Error; e != nil {
		t.Fatal(e)
	}
	view := f.preview(t)
	found := false
	for _, h := range view.Hosts {
		if h.ID == f.host.ID {
			found = h.Selected && !h.Available
		}
	}
	if !found {
		t.Fatal("失效准确grant被静默删除")
	}
	another := model.Host{ID: uuid.NewString(), Name: "新增组成员", DepartmentID: f.host.DepartmentID, IsActive: true}
	if e := f.db.Create(&another).Error; e != nil {
		t.Fatal(e)
	}
	if e := RequireHost(f.db, f.ctx, f.project, f.member.ID, another.ID); !errors.Is(e, ErrDenied) {
		t.Fatalf("新增主机扩张已有grant: %v", e)
	}
}

func TestInfrastructureDepartmentManagerFreshDelegationBoundary(t *testing.T) {
	f := newFixture(t)
	manager := model.User{ID: uuid.NewString(), Username: "department_manager", DepartmentID: f.actor.DepartmentID, IsActive: true}
	role := model.Role{ID: uuid.NewString(), Name: "infrastructure_manager", DisplayName: "部门基础设施管理"}
	for _, row := range []any{&manager, &role, &model.UserRole{UserID: manager.ID, RoleID: role.ID}} {
		if e := f.db.Create(row).Error; e != nil {
			t.Fatal(e)
		}
	}
	for _, code := range []string{access.PermissionProjectResourceRead, access.PermissionProjectResourceAssign, access.PermissionClusterUpdate} {
		if e := f.db.Create(&model.RolePermission{RoleID: role.ID, Permission: code}).Error; e != nil {
			t.Fatal(e)
		}
	}
	permissions, e := access.NewService(f.db)
	if e != nil {
		t.Fatal(e)
	}
	service := New(f.db, permissions, nil, "shared-test-signature")
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: manager.ID, DepartmentID: manager.DepartmentID})
	preview, e := service.Get(ctx, f.project, &manager)
	if e != nil {
		t.Fatal(e)
	}
	input := Input{Revision: preview.Revision, Hosts: []string{f.host.ID}}
	if e = service.Put(ctx, f.project, &manager, input, auditOK); e != nil {
		t.Fatalf("部门管理者不能配置准确授权: %v", e)
	}
	preview, e = service.Get(ctx, f.project, &manager)
	if e != nil {
		t.Fatal(e)
	}
	input.Revision = preview.Revision
	// Casbin 尚未重载时，当前数据库撤权仍须立即阻止委派。
	if e = f.db.Where("role_id = ? AND permission = ?", role.ID, access.PermissionClusterUpdate).Delete(&model.RolePermission{}).Error; e != nil {
		t.Fatal(e)
	}
	if e = service.Put(ctx, f.project, &manager, input, auditOK); !errors.Is(e, ErrForbidden) {
		t.Fatalf("沿用旧策略委派: %v", e)
	}
	if e = f.db.Create(&model.RolePermission{RoleID: role.ID, Permission: access.PermissionClusterUpdate}).Error; e != nil {
		t.Fatal(e)
	}
	manager.DepartmentID = uuid.NewString()
	if e = f.db.Model(&model.User{}).Where("uuid = ?", manager.ID).Update("department_id", manager.DepartmentID).Error; e != nil {
		t.Fatal(e)
	}
	if _, e = service.Get(ctx, f.project, &manager); !errors.Is(e, ErrForbidden) {
		t.Fatalf("跨部门管理者读取其他部门基础设施池: %v", e)
	}
}

func TestInfrastructurePreviewWorksAcrossInstancesWithConfiguredSigningKey(t *testing.T) {
	f := newFixture(t)
	preview := f.preview(t)
	another := New(f.db, f.permissions, nil, "test-preview-signing-key")
	if e := another.Put(f.ctx, f.project, &f.actor, Input{Revision: preview.Revision, Hosts: []string{f.host.ID}}, auditOK); e != nil {
		t.Fatalf("另一实例不能核对既有签名: %v", e)
	}
}

func TestInfrastructureClusterCandidateMatchesUsePolicy(t *testing.T) {
	f := newFixture(t)
	f.save(t, nil, []ClusterInput{{ID: f.cluster.ID, Namespaces: []string{"team-a", "team-b"}}})
	policy, err := LoadUsePolicy(f.db, f.ctx, f.project, f.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	option, ok := policy.ClusterCandidate(f.cluster)
	if !ok || option.AllNamespaces || len(option.Namespaces) != 2 {
		t.Fatalf("候选范围错误: %+v", option)
	}
	for _, namespace := range option.Namespaces {
		if !policy.AllowsCluster(f.cluster, namespace) {
			t.Fatalf("候选项未获授权: %s", namespace)
		}
	}
	for _, change := range []func(*model.KubernetesCluster){
		func(c *model.KubernetesCluster) { c.ID = uuid.NewString() },
		func(c *model.KubernetesCluster) { c.DepartmentID = uuid.NewString() },
		func(c *model.KubernetesCluster) { c.IsActive = false },
	} {
		cluster := f.cluster
		change(&cluster)
		if _, ok := policy.ClusterCandidate(cluster); ok {
			t.Fatal("返回了无权限或不可用的集群")
		}
	}
}
