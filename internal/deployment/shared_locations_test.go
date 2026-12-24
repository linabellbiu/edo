package deployment

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/cache"
	"edo/internal/database"
	"edo/internal/model"
)

func TestAssignedApplicationDoesNotGrantOwnerDeployments(t *testing.T) {
	s, db, endpoint := newDeploymentTestService(t)
	const actor = "shared-viewer"
	const target = "shared-project"
	const dept = database.DefaultDepartmentID
	role := configureDeploymentAuthorizationTestActor(t, db, target, dept, actor, "application.read", access.PermissionDeploymentRead, access.PermissionClusterRead, "kubernetes.workload.read")
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: target, DepartmentID: dept, UserID: actor})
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
	// 目标项目有自己的位置。同一账号即使有两个项目的权限，当前项目也只能返回自己的记录。
	configureDeploymentAuthorizationTestActor(t, db, app.ProjectID, dept, actor, "application.read", access.PermissionDeploymentRead, access.PermissionClusterRead, "kubernetes.workload.read")
	owner := WithLocationReader(database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: app.ProjectID, DepartmentID: dept, UserID: actor}), &viewer)
	local := model.DeploymentRecord{ID: "local-instance", ProjectID: target, DepartmentID: dept, ApplicationID: "local-app", PipelineRunID: "local-run", DeploymentPlanID: "local-plan", TargetID: "local-target", Status: model.DeploymentSucceeded}
	must(db.WithContext(ctx).Create(&local).Error)
	check := func() {
		t.Helper()
		rows, err := s.ListApplicationLocations(ctx)
		must(err)
		if len(rows) != 1 || rows[0].ID != local.ID || rows[0].ProjectID != target {
			t.Fatalf("目标项目应只显示自己的部署位置，实际 %+v", rows)
		}
	}
	denied := func(id string) {
		t.Helper()
		if state, _, err := s.CachedRuntimeState(ctx, id); !errors.Is(err, ErrDeploymentNotFound) || state != nil {
			t.Fatalf("目标项目读到原项目运行状态 %s: %+v %v", id, state, err)
		}
	}
	check()
	denied(docker.ID)
	denied(k8s.ID)
	for _, reader := range []context.Context{owner, ctx} {
		records, err := s.ListForPipelineRun(reader, run.ID, 20)
		must(err)
		scope, _ := database.DepartmentScopeFromContext(reader)
		if scope.ProjectID == target && len(records) != 0 || scope.ProjectID == app.ProjectID && len(records) != 2 {
			t.Fatalf("项目 %s 的运行记录隔离错误，返回 %d 条", scope.ProjectID, len(records))
		}
	}
	original, err := s.ListApplicationLocations(owner)
	if err != nil || len(original) != 2 || original[0].ID != docker.ID || original[1].ID != k8s.ID {
		t.Fatalf("原项目应显示 Docker 和 Kubernetes 位置: %d %v", len(original), err)
	}
	for _, row := range original {
		if row.ApplicationID != app.ID || row.ProjectID != app.ProjectID || row.WorkflowID != flow.ID || row.PipelineRunID != run.ID || row.CommandScript != "" {
			t.Fatalf("原项目实例身份或字段不正确: %s", row.ID)
		}
	}
	if _, err := s.currentDeployment(ctx, docker.ID); !errors.Is(err, ErrDeploymentNotFound) {
		t.Fatalf("不得扩展实例操作入口: %v", err)
	}
	if _, err := s.LocationObservation(ctx, k8s.ID); !errors.Is(err, ErrDeploymentNotFound) {
		t.Fatalf("不得扩展历史入口: %v", err)
	}
	if preview, err := s.RollbackPreview(ctx, k8s.ID); !errors.Is(err, ErrDeploymentNotFound) || preview != nil {
		t.Fatalf("目标项目不能预览原项目的镜像版本: %+v %v", preview, err)
	}
	if targets, err := s.ListTargets(ctx); err != nil || len(targets) != 0 {
		t.Fatalf("目标项目不能查看原项目部署目标: %+v %v", targets, err)
	}
	if targets, err := s.ListTargets(owner); err != nil || len(targets) != 1 || targets[0].ID != kubeTarget.ID {
		t.Fatalf("原项目应能查看自己的部署目标: %+v %v", targets, err)
	}
	if targets, err := s.ListTargets(t.Context()); !errors.Is(err, database.ErrProjectScope) || targets != nil {
		t.Fatalf("未选择项目时不应读取部署目标: %+v %v", targets, err)
	}
	if rows, err := s.ListApplicationLocations(t.Context()); !errors.Is(err, database.ErrProjectScope) || rows != nil {
		t.Fatalf("未选择项目时不应读取位置: %+v %v", rows, err)
	}
	if _, err := s.LocationObservation(t.Context(), k8s.ID); !errors.Is(err, ErrDeploymentNotFound) {
		t.Fatalf("未选择项目时不应读取历史: %v", err)
	}
	key, err := s.runtimeSnapshotKey(owner, &docker)
	must(err)
	cached := &RuntimeState{DeploymentID: docker.ID, Kind: "docker", Running: true, State: "running", Output: "hidden", StopConfigured: true, ResourceID: "private", usageContainers: []string{"private"}}
	s.runtimeSnapshots.Put(key, cached, time.Now().UTC())
	s.saveUsage(dockerUsageKey(key, cached), model.RuntimeUsageSample{At: time.Now(), CPUMillicores: 15}, time.Now())
	if state, status, err := s.CachedRuntimeState(owner, docker.ID); err != nil || state == nil || status.State != cache.SnapshotOK || !state.Running || state.Output != cached.Output || !state.StopConfigured || state.DeploymentID != docker.ID ||
		state.ResourceID != cached.ResourceID || state.Usage == nil || len(state.Usage.Samples) != 1 || state.Usage.Samples[0].CPUMillicores != 15 {
		t.Fatalf("原项目未返回已授权的实例和用量: %+v %+v %v", state, status, err)
	}
	if state, _, err := s.CachedRuntimeStateForUsage(owner, docker.ID, 60); err != nil || state == nil || state.Usage == nil || state.Usage.To.Sub(state.Usage.From) != time.Hour || len(state.Usage.Samples) != 1 {
		t.Fatalf("原项目展开图表未返回已授权的用量: %+v %v", state, err)
	}
	for _, reader := range []context.Context{ctx, t.Context(), database.WithDepartmentScope(ctx, database.DepartmentScope{ProjectID: target, DepartmentID: dept, UserID: actor, AllDepartments: true})} {
		if state, _, err := s.CachedRuntimeStateForUsage(reader, docker.ID, 60); !errors.Is(err, ErrDeploymentNotFound) || state != nil {
			t.Fatalf("错误项目读到已缓存的实例用量: %+v %v", state, err)
		}
	}
	must(db.Model(&viewer).Update("auth_version", viewer.AuthVersion+1).Error)
	if state, _, err := s.CachedRuntimeState(owner, docker.ID); err != nil || state == nil || state.Usage != nil {
		t.Fatalf("身份失效后仍能读取用量: %+v %v", state, err)
	}
	ctx = WithLocationReader(ctx, &viewer)
	check()
	denied(k8s.ID)
	must(db.Model(&model.Host{}).Where("uuid = ?", dockerTestHostID).Update("department_id", "other").Error)
	check()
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
	check()
	rbac := model.KubernetesRBACPolicy{ID: "shared-policy", ClusterID: cluster.ID, ProjectID: cluster.ProjectID, DepartmentID: dept, Enabled: true, DesiredEnabled: true, Status: "synced"}
	must(db.Create(&rbac).Error)
	check()
	denied(k8s.ID)
	must(db.Delete(&rbac).Error)
	check()

	for _, permission := range []string{"kubernetes.workload.read", access.PermissionClusterRead, access.PermissionDeploymentRead, "application.read"} {
		must(db.Where("role_id = ? AND permission = ?", role, permission).Delete(&model.RolePermission{}).Error)
		check()
		denied(k8s.ID)
		must(db.Create(&model.RolePermission{RoleID: role, Permission: permission}).Error)
	}
	check()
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
		check()
	}
	must(db.Delete(&assignment).Error)
	check()
	denied(k8s.ID)
	must(db.Create(&assignment).Error)
	check()
	newer := k8s
	newer.ID, newer.RowID, newer.ApplicationID = "shared-newer", 0, app.ID
	must(db.Create(&newer).Error)
	check()
	denied(k8s.ID)
	denied(newer.ID)
	if _, err := s.currentDeployment(owner, k8s.ID); !errors.Is(err, ErrDeploymentNotCurrent) {
		t.Fatalf("已有新版后仍能操作旧实例: %v", err)
	}
	if _, err := s.currentDeployment(owner, newer.ID); err != nil {
		t.Fatalf("原项目应能操作新实例: %v", err)
	}
	must(db.Model(&newer).Update("runtime_deleted_at", time.Now().UTC()).Error)
	check()
	denied(k8s.ID)
	denied(newer.ID)
	if _, err := s.currentDeployment(owner, newer.ID); !errors.Is(err, ErrRuntimeInstanceRemoved) {
		t.Fatalf("已删除实例仍可操作: %v", err)
	}

	t.Run("批量复核多个流水线的覆盖方案", func(t *testing.T) {
		const callback = "test:shared_location_queries"
		queries := 0
		must(db.Callback().Query().After("gorm:query").Register(callback, func(*gorm.DB) { queries++ }))
		t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
		count := func(expected int) int {
			t.Helper()
			check()
			queries = 0
			rows, err := s.ListApplicationLocations(owner)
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
				baseline = count(len(original) + 1)
			}
		}
		if got := count(len(original) + 12); got != baseline || baseline == 0 {
			t.Fatalf("位置查询应按批读取，单条 %d 次，多条 %d 次", baseline, got)
		}
	})
}
