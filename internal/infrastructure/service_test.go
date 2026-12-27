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
func TestInfrastructurePreviewTracksMemberDepartmentGrants(t *testing.T) {
	f := newFixture(t)
	// 资源所属部门与成员的直属部门可以不同。管理员本人的授权保持不变。
	department := model.Department{ID: uuid.NewString(), Name: "成员部门", IsActive: true}
	role := model.Role{ID: uuid.NewString(), Name: "member-deployer", DisplayName: "发布成员"}
	for _, row := range []any{&department, &role} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Model(&f.member).Update("department_id", department.ID).Error; err != nil {
		t.Fatal(err)
	}
	preview := f.preview(t)
	if err := f.db.Create(&model.DepartmentRole{DepartmentID: department.ID, RoleID: role.ID}).Error; err != nil {
		t.Fatal(err)
	}
	rejectStale := func() {
		t.Helper()
		input := Input{Revision: preview.Revision, Hosts: []string{f.host.ID}}
		if err := f.service.Put(f.ctx, f.project, &f.actor, input, auditOK); !errors.Is(err, ErrConflict) {
			t.Fatalf("变更成员部门授权后仍可提交旧预览: %v", err)
		}
	}
	rejectStale()
	preview = f.preview(t)
	if err := f.db.Create(&model.RolePermission{RoleID: role.ID, Permission: access.PermissionDeploymentExecute}).Error; err != nil {
		t.Fatal(err)
	}
	rejectStale()
	projects := f.hostProjects(t)
	if err := f.db.Create(&model.DepartmentPermission{DepartmentID: department.ID, Permission: access.PermissionDeploymentExecute, Effect: model.PermissionDeny}).Error; err != nil {
		t.Fatal(err)
	}
	input := HostProjectInput{Revision: projects.Revision, Remove: []string{f.project}}
	if err := f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, input, hostAuditOK); !errors.Is(err, ErrConflict) {
		t.Fatalf("变更部门拒绝规则后仍可提交旧的主机预览: %v", err)
	}
	f.save(t, []string{f.host.ID}, nil)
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

func TestInfrastructureDeploymentHostsStayInDepartment(t *testing.T) {
	f := newFixture(t)
	department := model.Department{ID: uuid.NewString(), Name: "其他部门", IsActive: true}
	host := model.Host{ID: uuid.NewString(), DepartmentID: department.ID, Name: "跨部门主机", Mode: model.HostModeSSH, IsActive: true}
	group := model.Environment{ID: uuid.NewString(), DepartmentID: department.ID, Name: "跨部门主机组", IsActive: true}
	endpoint := model.DockerEndpoint{ID: uuid.NewString(), DepartmentID: department.ID, Name: "跨部门端点", HostID: host.ID, IsActive: true}
	cluster := model.KubernetesCluster{ID: uuid.NewString(), DepartmentID: department.ID, Name: "其他部门集群", IsActive: true}
	for _, row := range []any{
		&department, &host, &group, &endpoint, &cluster,
		&model.EnvironmentHost{EnvironmentID: group.ID, HostID: host.ID},
		&model.EnvironmentHost{EnvironmentID: group.ID, HostID: f.host.ID},
		&model.HostCapability{HostID: f.host.ID, Kind: model.HostCapabilityKubernetes, Status: model.HostCapabilityReady, RuntimeID: cluster.ID},
		&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilitySSH, Status: model.HostCapabilityUnreachable},
		&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilityDocker, Status: model.HostCapabilityReady, RuntimeID: endpoint.ID},
		&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilityKubernetes, Status: model.HostCapabilityReady, RuntimeID: cluster.ID},
	} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	memberCtx := f.deploymentMember(t)
	member, err := f.service.Candidates(memberCtx, &f.member)
	if err != nil || len(member.Hosts) != 2 || member.Hosts[0].ID != model.BuiltinLocalHostID || member.Hosts[1].ID != f.host.ID || len(member.Environments) != 0 || len(member.Endpoints) != 0 {
		t.Fatalf("普通成员的继承模式跨部门返回候选: %+v %v", member, err)
	}
	checkAdmin := func() {
		t.Helper()
		result, err := f.service.Candidates(f.ctx, &f.actor)
		if err != nil || len(result.Hosts) != 2 || result.Hosts[0].ID != model.BuiltinLocalHostID || result.Hosts[1].ID != f.host.ID ||
			len(result.Hosts[1].Capabilities) != 0 || len(result.Hosts[1].EnvironmentIDs) != 0 ||
			len(result.Environments)+len(result.Endpoints) != 0 || len(result.Clusters) != 1 || result.Clusters[0].ID != f.cluster.ID {
			t.Fatalf("超管可选范围未按项目部门隔离: %+v %v", result, err)
		}
		if err := RequireHost(f.db, f.ctx, f.project, f.actor.ID, host.ID); !errors.Is(err, ErrDenied) {
			t.Fatalf("超管能直接使用其他部门的主机: %v", err)
		}
		if err := RequireTarget(f.db, f.ctx, model.DeploymentTarget{ProjectID: f.project, Platform: model.DeploymentSSH, HostIDs: []string{f.host.ID, host.ID}}, f.actor.ID); !errors.Is(err, ErrDenied) {
			t.Fatalf("混入其他部门主机未拒绝: %v", err)
		}
	}
	checkAdmin()
	f.save(t, []string{f.host.ID}, nil)
	checkAdmin()
	member, err = f.service.Candidates(memberCtx, &f.member)
	if err != nil || len(member.Hosts) != 1 || member.Hosts[0].ID != f.host.ID || len(member.Environments)+len(member.Endpoints)+len(member.Clusters) != 0 {
		t.Fatalf("普通成员的独立模式超出授权: %+v %v", member, err)
	}
	if err := f.db.Model(&model.User{}).Where("uuid = ?", f.actor.ID).Update("is_superuser", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Candidates(f.ctx, &f.actor); err == nil {
		t.Fatal("降权后仍能使用旧超管身份")
	}
}

func (f *fixture) deploymentMember(t *testing.T) context.Context {
	t.Helper()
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
	f.service = New(f.db, permissions, nil, "test-preview-signing-key")
	return database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: f.member.ID, ProjectID: f.project, DepartmentID: f.actor.DepartmentID})
}

func TestInfrastructureBusinessRoleCannotManageOrObtainTerminalAndCredential(t *testing.T) {
	f := newFixture(t)
	ctx := f.deploymentMember(t)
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
