package infrastructure

import (
	"errors"
	"slices"
	"testing"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (f *fixture) hostProjects(t *testing.T) HostProjects {
	t.Helper()
	result, err := f.service.GetHostProjects(f.ctx, f.host.ID, &f.actor)
	if err != nil || result.HostID != f.host.ID || len(result.Revision) != 64 {
		t.Fatalf("读取主机授权失败: %+v %v", result, err)
	}
	return result
}

func hostAuditOK(*gorm.DB, HostProject) error { return nil }

func TestHostProjectsPreserveSelectionAndProjectScope(t *testing.T) {
	f := newFixture(t)
	dept := model.Department{ID: uuid.NewString(), Name: "另一个部门", IsActive: true}
	other := model.Project{ID: uuid.NewString(), Name: "另一个项目", IsActive: true, DepartmentID: dept.ID}
	second := model.Host{ID: uuid.NewString(), DepartmentID: dept.ID, Name: "原主机", IsActive: true}
	cluster := model.KubernetesCluster{ID: uuid.NewString(), DepartmentID: dept.ID, Name: "原集群", IsActive: true}
	for _, row := range []any{&dept, &other, &second, &cluster} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	f.save(t, nil, []ClusterInput{{ID: f.cluster.ID, Namespaces: []string{"dev"}}})
	before := f.hostProjects(t)
	change := HostProjectInput{Revision: before.Revision, Add: []string{other.ID, f.project}}
	if err := f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, change, hostAuditOK); err != nil {
		t.Fatal(err)
	}
	next := f.hostProjects(t)
	for _, id := range change.Add {
		if !slices.ContainsFunc(next.Projects, func(p HostProject) bool { return p.ID == id && p.Selected && !p.Inherited }) {
			t.Fatalf("未回显授权: %+v", next)
		}
		if err := RequireHost(f.db, f.ctx, id, f.actor.ID, f.host.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, change, hostAuditOK); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧版本重复提交: %v", err)
	}
	preview, err := f.service.Get(f.ctx, other.ID, &f.actor)
	if err != nil || !slices.ContainsFunc(preview.Hosts, func(h HostItem) bool { return h.ID == second.ID && h.Selected }) ||
		!slices.ContainsFunc(preview.Clusters, func(c ClusterItem) bool { return c.ID == cluster.ID && c.Selected && c.AllNamespaces }) {
		t.Fatalf("错误修改继承资源: %+v %v", preview, err)
	}
	if err = f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, HostProjectInput{Revision: next.Revision, Remove: []string{other.ID}}, hostAuditOK); err != nil {
		t.Fatal(err)
	}
	if err = RequireHost(f.db, f.ctx, other.ID, f.actor.ID, f.host.ID); !errors.Is(err, ErrDenied) {
		t.Fatalf("跨部门撤权未生效: %v", err)
	}
	p := f.preview(t)
	if !slices.ContainsFunc(p.Hosts, func(h HostItem) bool { return h.ID == f.host.ID && h.Selected }) ||
		!slices.ContainsFunc(p.Clusters, func(c ClusterItem) bool {
			return c.ID == f.cluster.ID && c.Selected && !c.AllNamespaces && slices.Equal(c.Namespaces, []string{"dev"})
		}) {
		t.Fatalf("影响其他项目或命名空间: %+v", p)
	}
}

func TestHostProjectsInheritanceAndAtomicAudit(t *testing.T) {
	f := newFixture(t)
	other := model.Project{ID: uuid.NewString(), Name: "同部门", DepartmentID: f.actor.DepartmentID, IsActive: true}
	if err := f.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	p := f.hostProjects(t)
	if !slices.ContainsFunc(p.Projects, func(i HostProject) bool { return i.ID == f.project && i.Selected && i.Inherited }) {
		t.Fatal(p)
	}
	input := HostProjectInput{Revision: p.Revision, Remove: []string{other.ID, f.project}}
	n := 0
	err := f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, input, func(*gorm.DB, HostProject) error {
		n++
		if n == 2 {
			return errors.New("审计写入失败")
		}
		return nil
	})
	if !errors.Is(err, ErrUnavailable) || n != 2 || f.hostProjects(t).Revision != p.Revision {
		t.Fatalf("批量写入未回滚: %v %d", err, n)
	}
	if err = f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, input, hostAuditOK); err != nil {
		t.Fatal(err)
	}
	if err = RequireHost(f.db, f.deploymentMember(t), f.project, f.member.ID, f.host.ID); !errors.Is(err, ErrDenied) {
		t.Fatalf("继承项目取消选择后仍可使用: %v", err)
	}
}

func TestHostProjectsScopeAndRevocation(t *testing.T) {
	f := newFixture(t)
	ctx := database.WithDepartmentScope(f.ctx, database.DepartmentScope{UserID: f.member.ID, DepartmentID: f.member.DepartmentID})
	if _, err := f.service.GetHostProjects(ctx, f.host.ID, &f.member); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	role := model.Role{ID: uuid.NewString(), Name: "host_admin", DisplayName: "主机管理员"}
	foreign := model.Department{ID: uuid.NewString(), Name: "外部部门", IsActive: true}
	project := model.Project{ID: uuid.NewString(), DepartmentID: foreign.ID, Name: "外部项目", IsActive: true}
	host := model.Host{ID: uuid.NewString(), Name: "外部主机", DepartmentID: foreign.ID, IsActive: true}
	for _, row := range []any{&role, &model.UserRole{UserID: f.member.ID, RoleID: role.ID}, &foreign, &project, &host} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, code := range []string{access.PermissionProjectResourceRead, access.PermissionProjectResourceAssign, access.PermissionClusterUpdate} {
		if err := f.db.Create(&model.RolePermission{RoleID: role.ID, Permission: code}).Error; err != nil {
			t.Fatal(err)
		}
	}
	permissions, err := access.NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	service := New(f.db, permissions, nil)
	if _, err = service.GetHostProjects(ctx, host.ID, &f.member); !errors.Is(err, ErrForbidden) {
		t.Fatalf("越权读取主机: %v", err)
	}
	p, err := service.GetHostProjects(ctx, f.host.ID, &f.member)
	if err != nil || len(p.Projects) == 0 || slices.ContainsFunc(p.Projects, func(i HostProject) bool { return i.ID == project.ID || i.IsDefault }) {
		t.Fatalf("越权项目: %+v %v", p, err)
	}
	input := HostProjectInput{Revision: p.Revision, Add: []string{project.ID}, Remove: []string{f.project}}
	if err = service.PutHostProjects(ctx, f.host.ID, &f.member, input, hostAuditOK); !errors.Is(err, ErrForbidden) {
		t.Fatalf("越权写入: %v", err)
	}
	input.Add = nil
	if err = f.db.Where("role_id = ? AND permission = ?", role.ID, access.PermissionProjectResourceAssign).Delete(&model.RolePermission{}).Error; err != nil {
		t.Fatal(err)
	}
	if err = service.PutHostProjects(ctx, f.host.ID, &f.member, input, hostAuditOK); !errors.Is(err, ErrForbidden) {
		t.Fatalf("撤权后仍可修改: %v", err)
	}
}

func TestHostProjectsRejectStaleOrMisboundChanges(t *testing.T) {
	f := newFixture(t)
	second := model.Host{ID: uuid.NewString(), Name: "同部门另一主机", DepartmentID: f.actor.DepartmentID, IsActive: true}
	if err := f.db.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	p := f.hostProjects(t)
	input := HostProjectInput{Revision: p.Revision, Remove: []string{f.project}}
	if err := f.service.PutHostProjects(f.ctx, second.ID, &f.actor, input, hostAuditOK); !errors.Is(err, ErrConflict) {
		t.Fatalf("另一主机复用预览: %v", err)
	}
	duplicate := input
	duplicate.Add = []string{f.project}
	if err := f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, duplicate, hostAuditOK); !errors.Is(err, ErrInvalid) {
		t.Fatalf("重复目标未拒绝: %v", err)
	}
	f.save(t, []string{f.host.ID}, nil)
	if err := f.service.PutHostProjects(f.ctx, f.host.ID, &f.actor, input, hostAuditOK); !errors.Is(err, ErrConflict) {
		t.Fatalf("覆盖项目页并发修改: %v", err)
	}
}
