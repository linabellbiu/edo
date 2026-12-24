package pipeline

import (
	"context"
	"edo/internal/model"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"
)

func TestApplicationInfrastructureUsesOwnerProjectAndFiltersRevokedReferences(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	member := projectReferenceOrdinaryOwner(t, f)
	host := model.Host{ID: uuid.NewString(), Name: "原项目部署主机", Mode: model.HostModeSSH, IsActive: true}
	endpoint := model.DockerEndpoint{ID: uuid.NewString(), Name: "原项目运行时", HostID: host.ID, IsActive: true}
	f.put(t, &host, &endpoint)
	f.save(t, model.WorkflowNodeConfig{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentDocker, HostID: host.ID, RuntimeID: endpoint.ID}}})
	f.put(t, &model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: f.app.ProjectID, Revision: 1, UpdatedBy: "test"}, &model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: f.app.ProjectID, HostID: host.ID})
	// 访问项目明确无授权，不能把它误当成应用原配置的资源归属。
	if e := f.db.Create(&model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: f.assignment.TargetProjectID, Revision: 1, UpdatedBy: "test"}).Error; e != nil {
		t.Fatal(e)
	}
	if result, e := f.service.ListApplicationOperationResources(f.shared, f.app.ID); e == nil || len(result.Hosts) > 0 || len(result.DockerEndpoints) > 0 {
		t.Fatal("应用分配不能开放来源项目的基础设施目录")
	}
	result, e := f.service.ListApplicationOperationResources(member, f.app.ID)
	if e != nil || len(result.Hosts) != 1 || len(result.DockerEndpoints) != 1 {
		t.Fatalf("原项目应使用本项目的授权: %+v %v", result, e)
	}
	if e = f.db.Where("project_id = ?", f.app.ProjectID).Delete(&model.ProjectInfrastructureHostGrant{}).Error; e != nil {
		t.Fatal(e)
	}
	result, e = f.service.ListApplicationOperationResources(member, f.app.ID)
	if e != nil || len(result.Hosts) != 0 || len(result.DockerEndpoints) != 0 {
		t.Fatalf("撤销后仍作为普通候选: %+v %v", result, e)
	}
	var workflow model.ReleaseWorkflow
	if e = f.db.WithContext(f.owner).First(&workflow, "uuid = ?", f.workflow.ID).Error; e != nil || workflow.Stages[0].Tasks[0].Config.InlineDeploymentPlan.DeploymentTarget.HostID != host.ID {
		t.Fatalf("撤权改写既有配置: %v %+v", e, workflow)
	}
}

func TestInfrastructureNewRunUsesResolvedAuthorityWithoutRequestIdentity(t *testing.T) {
	f := newInactiveEnvironmentGuardFixture(t)
	if e := f.db.Create(&model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: f.application.ProjectID, Revision: 1, UpdatedBy: "admin"}).Error; e != nil {
		t.Fatal(e)
	}
	for _, actor := range []string{"admin", "system"} {
		t.Run(actor, func(t *testing.T) {
			run, e := f.service.newResolvedWorkflowRun(context.Background(), f.application, f.activeWorkflow, f.activeWorkflow.Source, "manual", "refs/heads/main", strings.Repeat("a", 40), actor, "", time.Now().UTC())
			if e != nil {
				t.Fatal(e)
			}
			snapshot, e := parseWorkflowSnapshot(run)
			if e != nil {
				t.Fatal(e)
			}
			if snapshot.AuthorityID != "admin" || snapshot.TaskFailures["deploy"] != "" || snapshot.DeploymentTargets["deploy"].HostID == "" {
				t.Fatalf("后台创建运行没有沿真实授权人核验: %+v", snapshot.TaskFailures)
			}
		})
	}
}
