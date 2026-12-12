package deployment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/cache"
	"edo/internal/database"
	"edo/internal/model"
)

func TestSharedApplicationLocationsOnlyCurrentAuthorizedRuntime(t *testing.T) {
	s, db, endpoint := newDeploymentTestService(t)
	const actor = "shared-viewer"
	const target = "shared-project"
	const dept = database.DefaultDepartmentID
	role := configureDeploymentAuthorizationTestActor(t, db, target, dept, actor, "application.read", access.PermissionDeploymentRead, access.PermissionClusterRead, "kubernetes.workload.read")
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: target, DepartmentID: dept, UserID: actor})
	app := model.Application{ID: "shared-app", Name: "shared_app", RepositoryID: "shared-repo", IsActive: true}
	assignment := model.ApplicationProjectAssignment{ID: "shared-assignment", TargetProjectID: target, ApplicationID: app.ID}
	cluster := model.KubernetesCluster{ID: "shared-cluster", Name: "shared_cluster", IsActive: true}
	kubeTarget := model.DeploymentTarget{ID: "shared-target", Name: "shared_target", Platform: model.DeploymentKubernetes, RuntimeID: cluster.ID, Namespace: "sandbox", WorkloadName: "api", ContainerName: "api"}
	plan := model.DeploymentPlan{ID: "shared-plan", Name: "shared_plan", Kind: model.DeploymentPlanKubernetes, DeploymentTargetID: kubeTarget.ID}
	flow := model.ReleaseWorkflow{ID: "shared-workflow", ApplicationID: app.ID, Name: "shared_flow", IsActive: true, Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{
		{ID: "kube", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentPlanID: plan.ID}},
		{ID: "docker", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{
			Kind: model.DeploymentPlanDocker, DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: endpoint, WorkloadName: "api"}}}},
	}}}}
	run := model.PipelineRun{ID: "shared-run", WorkflowID: flow.ID, ApplicationID: app.ID}
	k8s := model.DeploymentRecord{ID: "shared-kube", PipelineRunID: run.ID, WorkflowNodeID: "kube", DeploymentPlanID: plan.ID, TargetID: kubeTarget.ID, Platform: model.DeploymentKubernetes, DeploymentPlanKind: plan.Kind, RuntimeID: cluster.ID, Namespace: kubeTarget.Namespace, WorkloadName: "api", ContainerName: "api", Status: model.DeploymentSucceeded, ErrorMessage: "hidden", CommandScript: "hidden"}
	dockerPlanID, dockerTargetID := model.InlineDeploymentIdentity(flow.ID, "docker")
	docker := model.DeploymentRecord{ID: "shared-docker", ApplicationID: app.ID, PipelineRunID: run.ID, WorkflowNodeID: "docker", DeploymentPlanID: dockerPlanID, TargetID: dockerTargetID, Platform: model.DeploymentDocker, DeploymentPlanKind: model.DeploymentPlanDocker, RuntimeID: endpoint, HostID: dockerTestHostID, WorkloadName: "api", Status: model.DeploymentSucceeded}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []any{&model.GitRepository{ID: app.RepositoryID, Name: "shared_repo"}, &app, &assignment, &cluster, &kubeTarget, &plan, &flow, &run, &k8s, &docker} {
		must(db.Create(v).Error)
	}
	var viewer model.User
	must(db.First(&viewer, "uuid = ?", actor).Error)
	ctx = WithLocationReader(ctx, &viewer)
	check := func(ids ...string) {
		t.Helper()
		rows, err := s.ListApplicationLocations(ctx)
		must(err)
		var got []string
		for _, r := range rows {
			if !r.SharedReadOnly || r.ApplicationID != app.ID || r.ProjectID != app.ProjectID || r.WorkflowID != flow.ID || r.PipelineRunID != run.ID || r.ErrorMessage != "" || r.CommandScript != "" || r.KubernetesUID != "" {
				t.Fatalf("共享实例身份或字段不正确: %s", r.ID)
			}
			got = append(got, r.ID)
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("共享位置 %v，期望 %v", got, ids)
		}
	}
	denied := func(id string) {
		t.Helper()
		if state, _, err := s.CachedRuntimeState(ctx, id); !errors.Is(err, ErrDeploymentNotFound) || state != nil {
			t.Fatalf("未授权运行状态 %s: %+v %v", id, state, err)
		}
	}
	check(docker.ID, k8s.ID)
	must(db.Model(&viewer).Update("auth_version", viewer.AuthVersion+1).Error)
	check()
	denied(k8s.ID)
	ctx = WithLocationReader(ctx, &viewer)
	check(docker.ID, k8s.ID)
	owner := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: app.ProjectID, DepartmentID: dept, UserID: "operator"})
	original, err := s.ListApplicationLocations(owner)
	if err != nil || len(original) != 2 || original[0].SharedReadOnly || original[1].SharedReadOnly {
		t.Fatalf("原项目记录不应被标为共享: %d %v", len(original), err)
	}
	if _, err := s.currentDeployment(ctx, docker.ID); !errors.Is(err, ErrDeploymentNotFound) {
		t.Fatalf("不得扩展实例操作入口: %v", err)
	}
	if _, err := s.LocationObservation(ctx, k8s.ID); !errors.Is(err, ErrDeploymentNotFound) {
		t.Fatalf("不得扩展历史入口: %v", err)
	}
	if state, status, err := s.CachedRuntimeState(ctx, k8s.ID); err != nil || state != nil || status.State != cache.SnapshotUnavailable {
		t.Fatalf("无工作负载 UID 时只能显示不可用: %+v %+v %v", state, status, err)
	}
	key, err := s.runtimeSnapshotKey(ctx, &docker)
	must(err)
	cached := &RuntimeState{Kind: "docker", Running: true, State: "running", Output: "hidden", StopConfigured: true, ResourceID: "private", usageContainers: []string{"private"}}
	s.runtimeSnapshots.Put(key, cached, time.Now().UTC())
	s.saveUsage(dockerUsageKey(key, cached), model.RuntimeUsageSample{At: time.Now(), CPUMillicores: 15}, time.Now())
	if state, status, err := s.CachedRuntimeState(ctx, docker.ID); err != nil || state == nil || status.State != cache.SnapshotOK || !state.Running || state.Output != "" || state.StopConfigured || state.DeploymentID != docker.ID ||
		state.ResourceID != "" || state.Usage == nil || len(state.Usage.Samples) != 1 || state.Usage.Samples[0].CPUMillicores != 15 {
		t.Fatalf("仅共享运行摘要: %+v %+v %v", state, status, err)
	}
	if state, _, err := s.CachedRuntimeStateForUsage(ctx, docker.ID, 60); err != nil || state == nil || state.ResourceID != "" ||
		state.StopConfigured || state.Output != "" || state.Usage == nil || state.Usage.To.Sub(state.Usage.From) != time.Hour || len(state.Usage.Samples) != 1 {
		t.Fatalf("共享位置展开图表只能读取当前授权的用量: %+v %v", state, err)
	}
	must(db.Model(&model.Host{}).Where("uuid = ?", dockerTestHostID).Update("department_id", "other").Error)
	check(k8s.ID)
	denied(docker.ID)
	if state, _, err := s.CachedRuntimeStateForUsage(ctx, docker.ID, 60); !errors.Is(err, ErrDeploymentNotFound) || state != nil {
		t.Fatalf("目标主机移出授权范围后仍能展开历史: %+v %v", state, err)
	}
	must(db.Model(&model.Host{}).Where("uuid = ?", dockerTestHostID).Update("department_id", dept).Error)

	must(db.Create(&model.ProjectInfrastructureAuthorization{ProjectID: target}).Error)
	grant := model.ProjectInfrastructureClusterGrant{ProjectID: target, ClusterID: cluster.ID, Namespaces: []string{"other"}}
	must(db.Create(&grant).Error)
	check()
	denied(k8s.ID)
	must(db.Model(&grant).Where("project_id = ?", target).Select("Namespaces").Updates(model.ProjectInfrastructureClusterGrant{Namespaces: []string{k8s.Namespace}}).Error)
	check(k8s.ID)
	rbac := model.KubernetesRBACPolicy{ID: "shared-policy", ClusterID: cluster.ID, ProjectID: cluster.ProjectID, DepartmentID: dept, Enabled: true, DesiredEnabled: true, Status: "synced"}
	must(db.Create(&rbac).Error)
	check()
	denied(k8s.ID)
	must(db.Delete(&rbac).Error)
	check(k8s.ID)

	for _, permission := range []string{"kubernetes.workload.read", access.PermissionClusterRead, access.PermissionDeploymentRead, "application.read"} {
		must(db.Where("role_id = ? AND permission = ?", role, permission).Delete(&model.RolePermission{}).Error)
		check()
		denied(k8s.ID)
		must(db.Create(&model.RolePermission{RoleID: role, Permission: permission}).Error)
	}
	check(k8s.ID)
	for _, change := range []struct {
		query          *gorm.DB
		field          string
		invalid, valid any
	}{
		{db.Model(&cluster), "is_active", false, true},
		{db.Model(&cluster), "department_id", "other", dept},
		{db.Model(&kubeTarget), "namespace", "other", k8s.Namespace},
		{db.Model(&app), "is_active", false, true},
		{db.Model(&model.User{}).Where("uuid = ?", actor), "is_active", false, true},
		{db.Model(&model.Project{}).Where("uuid = ?", target), "is_active", false, true},
		{db.Model(&model.Project{}).Where("uuid = ?", app.ProjectID), "is_active", false, true},
	} {
		must(change.query.Session(&gorm.Session{}).Update(change.field, change.invalid).Error)
		check()
		denied(k8s.ID)
		must(change.query.Session(&gorm.Session{}).Update(change.field, change.valid).Error)
		check(k8s.ID)
	}
	must(db.Delete(&assignment).Error)
	check()
	denied(k8s.ID)
	must(db.Create(&assignment).Error)
	check(k8s.ID)
	newer := k8s
	newer.ID, newer.RowID, newer.ApplicationID = "shared-newer", 0, app.ID
	must(db.Create(&newer).Error)
	check(newer.ID)
	denied(k8s.ID)
	must(db.Model(&newer).Update("runtime_deleted_at", time.Now().UTC()).Error)
	check()
	denied(k8s.ID)
	denied(newer.ID)

	t.Run("批量复核多个流水线的覆盖方案", func(t *testing.T) {
		const callback = "test:shared_location_queries"
		queries := 0
		must(db.Callback().Query().After("gorm:query").Register(callback, func(*gorm.DB) { queries++ }))
		t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
		count := func(expected int) int {
			t.Helper()
			queries = 0
			rows, err := s.ListApplicationLocations(ctx)
			if err != nil || len(rows) != expected {
				t.Fatalf("读取 %d 个部署位置得到 %d 个: %v", expected, len(rows), err)
			}
			return queries
		}
		baseline := 0
		for i := range 12 {
			override := &model.WorkflowDeploymentOverride{DeploymentTarget: &kubeTarget}
			node := model.WorkflowNode{ID: "kube", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{DeploymentPlanID: plan.ID, DeploymentOverride: override}}
			workflow := model.ReleaseWorkflow{ID: fmt.Sprintf("batch-workflow-%d", i), ApplicationID: app.ID, Name: fmt.Sprintf("batch_%d", i), IsActive: true, Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{node}}}}
			pipeline := model.PipelineRun{ID: fmt.Sprintf("batch-run-%d", i), WorkflowID: workflow.ID, ApplicationID: app.ID}
			record := k8s
			record.ID, record.RowID, record.PipelineRunID = fmt.Sprintf("batch-instance-%d", i), 0, pipeline.ID
			record.DeploymentPlanID, _ = model.InlineDeploymentIdentity(workflow.ID, node.ID)
			must(db.Create(&workflow).Error)
			must(db.Create(&pipeline).Error)
			must(db.Create(&record).Error)
			if i == 0 {
				baseline = count(1)
			}
		}
		if got := count(12); got != baseline || baseline == 0 {
			t.Fatalf("位置查询应按批读取，单条 %d 次，多条 %d 次", baseline, got)
		}
	})
}
