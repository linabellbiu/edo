package infrastructure

import (
	"errors"
	"testing"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestInfrastructureHostAssignedToMultipleProjects(t *testing.T) {
	f := newFixture(t)
	member := f.deploymentMember(t)
	dept := model.Department{ID: uuid.NewString(), Name: "运维", IsActive: true}
	other := model.Project{ID: uuid.NewString(), DepartmentID: f.actor.DepartmentID, Name: "第二个项目", IsActive: true}
	host := model.Host{ID: uuid.NewString(), DepartmentID: dept.ID, ProjectID: uuid.NewString(), Name: "已有主机", IsActive: true, Mode: model.HostModeSSH}
	ep := model.DockerEndpoint{ID: uuid.NewString(), DepartmentID: dept.ID, ProjectID: host.ProjectID, HostID: host.ID, Name: "主机端点", IsActive: true}
	group := model.Environment{ID: uuid.NewString(), DepartmentID: dept.ID, Name: "来源主机组", IsActive: true}
	for _, row := range []any{&dept, &other, &host, &ep, &group, &model.EnvironmentHost{HostID: host.ID, EnvironmentID: group.ID},
		&model.Host{ID: uuid.NewString(), DepartmentID: dept.ID, Name: "未授权主机", IsActive: true},
		&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilityDocker, RuntimeID: ep.ID, Status: model.HostCapabilityReady}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, project := range []string{f.project, other.ID} {
		preview, err := f.service.Get(f.ctx, project, &f.actor)
		if err != nil || len(preview.AdditionalHosts) != 2 {
			t.Fatalf("未列出已有主机: %+v %v", preview, err)
		}
		input := Input{Revision: preview.Revision, Hosts: []string{f.host.ID}, AddedHostIDs: []string{host.ID}, Clusters: []ClusterInput{{ID: f.cluster.ID, Namespaces: []string{"dev"}}}}
		if err := f.service.Put(f.ctx, project, &f.actor, input, auditOK); err != nil {
			t.Fatal(err)
		}
		if err := RequireHost(f.db, f.ctx, project, f.actor.ID, host.ID); err != nil {
			t.Fatal(err)
		}
	}
	// 再次保存已有选择必须保留原有委派和命名空间。
	f.save(t, []string{f.host.ID, host.ID}, []ClusterInput{{ID: f.cluster.ID, Namespaces: []string{"dev"}}})
	options, err := f.service.Candidates(member, &f.member)
	if err != nil || len(options.Hosts) != 2 || len(options.Endpoints) != 1 || options.Endpoints[0].ID != ep.ID || len(options.Environments) != 0 || len(options.Clusters) != 1 || options.Clusters[0].AllNamespaces {
		t.Fatalf("主机分配影响了其他资源: %+v %v", options, err)
	}
	if err := f.db.WithContext(member).First(&model.Host{}, "uuid = ?", host.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("部署授权泄漏到主机管理: %v", err)
	}
	read := database.WithDeploymentInfrastructure(member)
	if err := f.db.WithContext(read).First(&model.DockerEndpoint{}, "uuid = ?", ep.ID).Error; err != nil {
		t.Fatal(err)
	}
	var stored model.Host
	if err := f.db.First(&stored, "uuid = ?", host.ID).Error; err != nil || stored.DepartmentID != dept.ID || stored.ProjectID != host.ProjectID {
		t.Fatalf("原主机归属被改写: %v", err)
	}
	f.save(t, []string{f.host.ID}, nil)
	if err := RequireTarget(f.db, member, model.DeploymentTarget{ProjectID: f.project, HostID: host.ID, Platform: model.DeploymentDocker}, f.member.ID); !errors.Is(err, ErrDenied) {
		t.Fatalf("撤销后仍可执行: %v", err)
	}
	if err := f.db.WithContext(read).First(&model.DockerEndpoint{}, "uuid = ?", ep.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("撤销后仍可读取端点: %v", err)
	}
	if err := RequireHost(f.db, f.ctx, other.ID, f.actor.ID, host.ID); err != nil {
		t.Fatalf("移除一个项目影响了另一个项目: %v", err)
	}
	if err := f.db.Model(&host).Update("department_id", uuid.NewString()).Error; err != nil {
		t.Fatal(err)
	}
	if err := RequireHost(f.db, f.ctx, other.ID, f.actor.ID, host.ID); !errors.Is(err, ErrDenied) {
		t.Fatalf("调部门后仍可沿用旧授权: %v", err)
	}
}

func TestInfrastructureDepartmentAdminCannotAssignForeignHost(t *testing.T) {
	f := newFixture(t)
	role := model.Role{ID: uuid.NewString(), Name: "dept_admin", DisplayName: "部门授权管理员"}
	dept := model.Department{ID: uuid.NewString(), Name: "独立部门", IsActive: true}
	host := model.Host{ID: uuid.NewString(), DepartmentID: dept.ID, Name: "外部主机", IsActive: true}
	for _, row := range []any{&dept, &host, &role, &model.UserRole{UserID: f.member.ID, RoleID: role.ID}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, code := range []string{access.PermissionProjectResourceRead, access.PermissionProjectResourceAssign, access.PermissionClusterUpdate} {
		if err := f.db.Create(&model.RolePermission{RoleID: role.ID, Permission: code}).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := f.deploymentMember(t)
	preview, err := f.service.Get(ctx, f.project, &f.member)
	if err != nil || len(preview.AdditionalHosts) != 0 {
		t.Fatalf("部门管理员可见其他部门的待选主机: %+v %v", preview, err)
	}
	if err := f.service.Put(ctx, f.project, &f.member, Input{Revision: preview.Revision, AddedHostIDs: []string{host.ID}}, auditOK); !errors.Is(err, ErrForbidden) {
		t.Fatalf("跨部门添加主机未被拒绝: %v", err)
	}
	input := Input{Revision: f.preview(t).Revision, AddedHostIDs: []string{host.ID}}
	if err := f.db.Model(&host).Update("name", "已变化").Error; err != nil {
		t.Fatal(err)
	}
	if err := f.service.Put(f.ctx, f.project, &f.actor, input, auditOK); !errors.Is(err, ErrConflict) {
		t.Fatalf("资源变化后旧预览仍可委派: %v", err)
	}
}
