package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

type applicationCatalogFixture struct {
	service    *Service
	db         *gorm.DB
	owner      context.Context
	shared     context.Context
	app        model.Application
	assignment model.ApplicationProjectAssignment
	role       string
	repoID     string
	workflow   model.ReleaseWorkflow
}

func newApplicationCatalogFixture(t *testing.T) *applicationCatalogFixture {
	t.Helper()
	return newApplicationCatalogOwnerFixture(t, false)
}

func newApplicationCatalogOwnerFixture(t *testing.T, ordinaryOwner bool) *applicationCatalogFixture {
	t.Helper()
	service, db, _, repoID := newPipelineTestService(t)
	testutil.CreateAdmin(t, db)
	var admin model.User
	if err := db.First(&admin, "username = ?", "admin").Error; err != nil {
		t.Fatal(err)
	}
	permissions, err := access.NewService(db)
	if err != nil {
		t.Fatal(err)
	}
	target, err := permissions.CreateProject(t.Context(), &admin, "资源目录目标", "", admin.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := permissions.CreateUser(t.Context(), "catalog_operator", "目录操作者", "correct horse battery staple", nil)
	if err != nil {
		t.Fatal(err)
	}
	role, err := permissions.CreateRole(t.Context(), access.RoleInput{Name: "application_catalog_role", DisplayName: "应用操作目录", Permissions: []string{"application.read", "workflow.read", "repository.read", "build_plan.read", "deployment_plan.read", "image_registry.read", "deployment.read", "cluster.read", "delivery_variable.read", "application_database.read", "notification.read"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := grantProjectRole(t.Context(), permissions, &admin, target.ID, actor.ID, role.ID); err != nil {
		t.Fatal(err)
	}
	ownerProjectID := database.DefaultProjectID(admin.DepartmentID)
	if ordinaryOwner {
		project, err := permissions.CreateProject(t.Context(), &admin, "资源所属项目", "", admin.DepartmentID)
		if err != nil {
			t.Fatal(err)
		}
		ownerProjectID = project.ID
		if err := db.Model(&model.GitRepository{}).Where("uuid = ?", repoID).Update("project_id", ownerProjectID).Error; err != nil {
			t.Fatal(err)
		}
	}
	owner := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: admin.ID, DepartmentID: admin.DepartmentID, ProjectID: ownerProjectID})
	app := model.Application{ID: uuid.NewString(), Name: "catalog_application", RepositoryID: repoID, ProjectID: ownerProjectID, DepartmentID: admin.DepartmentID}
	workflow := model.ReleaseWorkflow{ID: uuid.NewString(), ApplicationID: app.ID, Name: "应用目录流水线"}
	assignment := model.ApplicationProjectAssignment{ID: uuid.NewString(), ApplicationID: app.ID, TargetProjectID: target.ID}
	for _, row := range []any{&app, &workflow, &assignment} {
		if err := db.WithContext(owner).Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	shared := access.WithApplicationExecutionAccess(database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: actor.ID, DepartmentID: app.DepartmentID, ProjectID: app.ProjectID}), access.ApplicationExecutionAccess{ProjectID: target.ID, AssignmentID: assignment.ID, ApplicationID: app.ID})
	service.ConfigureDeliveryAccess(permissions)
	return &applicationCatalogFixture{service: service, db: db, owner: owner, shared: shared, app: app, assignment: assignment, role: role.ID, repoID: repoID, workflow: workflow}
}
func (f *applicationCatalogFixture) save(t *testing.T, c model.WorkflowNodeConfig) {
	t.Helper()
	f.workflow.Stages = []model.WorkflowStage{{ID: "deploy", Tasks: []model.WorkflowNode{{ID: "task", Type: model.WorkflowNodeDeploy, Config: c}}}}
	if err := f.db.WithContext(f.owner).Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.workflow.ID).Select("stages").Updates(f.workflow).Error; err != nil {
		t.Fatal(err)
	}
}
func (f *applicationCatalogFixture) put(t *testing.T, rows ...any) {
	t.Helper()
	for _, row := range rows {
		if err := f.db.WithContext(f.owner).Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestApplicationOperationHostCapabilitiesFollowClusterAccess(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	member := projectReferenceOrdinaryOwner(t, f)
	host := model.Host{ID: uuid.NewString(), Name: "关联主机", Mode: model.HostModeSSH, IsActive: true}
	group := model.Environment{ID: uuid.NewString(), Name: "关联主机组", IsActive: true}
	cluster := model.KubernetesCluster{ID: uuid.NewString(), Name: "主机关联集群", IsActive: true}
	f.put(t, &host, &group, &cluster,
		&model.EnvironmentHost{HostID: host.ID, EnvironmentID: group.ID},
		&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilitySSH, Status: model.HostCapabilityReady},
		&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilityKubernetes, RuntimeID: cluster.ID, Status: model.HostCapabilityReady, Version: "private-k8s-version"},
		&model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: f.app.ProjectID, Revision: 1},
		&model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: f.app.ProjectID, HostID: host.ID},
	)
	f.workflow.Stages = []model.WorkflowStage{{ID: "deploy", Tasks: []model.WorkflowNode{
		{ID: "ssh", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{
			Kind: model.DeploymentPlanScript, DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentSSH, EnvironmentID: group.ID, HostIDs: []string{host.ID}},
		}}},
		{ID: "cluster", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{
			Kind: model.DeploymentPlanKubernetes, DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentKubernetes, RuntimeID: cluster.ID},
		}}},
	}}}
	if err := f.db.WithContext(f.owner).Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.workflow.ID).Select("stages").Updates(f.workflow).Error; err != nil {
		t.Fatal(err)
	}
	check := func(visible bool) {
		t.Helper()
		result, err := f.service.ListApplicationOperationResources(member, f.app.ID)
		if err != nil || len(result.Hosts) != 1 || result.Hosts[0]["id"] != host.ID || len(result.Environments) != 1 {
			t.Fatalf("主机候选不完整: %+v %v", result, err)
		}
		for _, hosts := range []any{result.Hosts, result.Environments[0]["hosts"]} {
			data, err := json.Marshal(hosts)
			if err != nil || !strings.Contains(string(data), `"kind":"ssh"`) || strings.Contains(string(data), cluster.ID) != visible ||
				strings.Contains(string(data), "private-k8s-version") != visible || (len(result.Clusters) > 0) != visible {
				t.Fatalf("主机能力与集群授权不一致: %s %+v %v", data, result.Clusters, err)
			}
		}
	}
	check(false)
	f.put(t, &model.ProjectInfrastructureClusterGrant{ID: uuid.NewString(), ProjectID: f.app.ProjectID, ClusterID: cluster.ID, AllNamespaces: true, Namespaces: []string{}})
	check(true)
	if err := f.db.Where("role_id = ? AND permission = ?", f.role, "cluster.read").Delete(&model.RolePermission{}).Error; err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestApplicationOperationSuperuserHostsStayInProjectDepartment(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx, resource := applicationSuperuserTestAccess(t, f)
	local := model.Host{ID: uuid.NewString(), Name: "项目部门主机", Mode: model.HostModeSSH, IsActive: true}
	group := model.Environment{ID: uuid.NewString(), Name: "项目部门主机组", IsActive: true}
	endpoint := model.DockerEndpoint{ID: uuid.NewString(), HostID: local.ID, Name: "项目部门连接", IsActive: true}
	f.put(t, &local, &group, &endpoint, &model.EnvironmentHost{EnvironmentID: group.ID, HostID: local.ID})
	host := model.Host{ID: uuid.NewString(), DepartmentID: uuid.NewString(), Name: "其他部门主机", Mode: model.HostModeSSH, IsActive: true}
	foreignGroup := model.Environment{ID: uuid.NewString(), DepartmentID: host.DepartmentID, Name: "其他部门主机组", IsActive: true}
	foreignEndpoint := model.DockerEndpoint{ID: uuid.NewString(), DepartmentID: host.DepartmentID, HostID: host.ID, Name: "其他部门连接", IsActive: true}
	cluster := model.KubernetesCluster{ID: uuid.NewString(), DepartmentID: host.DepartmentID, Name: "其他部门集群", IsActive: true}
	for _, row := range []any{&host, &foreignGroup, &foreignEndpoint, &cluster,
		&model.EnvironmentHost{EnvironmentID: group.ID, HostID: host.ID},
		&model.EnvironmentHost{EnvironmentID: foreignGroup.ID, HostID: local.ID},
		&model.HostCapability{HostID: local.ID, Kind: model.HostCapabilityDocker, RuntimeID: foreignEndpoint.ID, Status: model.HostCapabilityReady},
		&model.HostCapability{HostID: local.ID, Kind: model.HostCapabilityKubernetes, RuntimeID: cluster.ID, Status: model.HostCapabilityReady}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	result, err := f.service.ListApplicationOperationResources(resource.DataContext(ctx), f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil || !strings.Contains(string(data), local.ID) || !strings.Contains(string(data), group.ID) || !strings.Contains(string(data), endpoint.ID) {
		t.Fatalf("超管缺少项目部门的主机候选: %s %v", data, err)
	}
	for _, id := range []string{host.ID, foreignGroup.ID, foreignEndpoint.ID, cluster.ID} {
		if strings.Contains(string(data), id) {
			t.Fatalf("超管候选混入其他部门的主机、主机组、运行时或集群: %s", data)
		}
	}
}

func TestApplicationAndPipelineUseOnlyAssignedExternalHost(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx, resource := applicationSuperuserTestAccess(t, f)
	ctx = resource.DataContext(ctx)
	owner := model.Department{ID: uuid.NewString(), Name: "主机管理部门", IsActive: true}
	host := model.Host{ID: uuid.NewString(), Name: "项目添加的主机", DepartmentID: owner.ID, Mode: model.HostModeSSH, IsActive: true}
	group := model.Environment{ID: uuid.NewString(), Name: "原主机组", DepartmentID: owner.ID, IsActive: true}
	grant := model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: f.app.ProjectID, HostID: host.ID, SourceDepartmentID: owner.ID, TargetDepartmentID: f.app.DepartmentID}
	for _, row := range []any{&owner, &host, &group, &model.EnvironmentHost{HostID: host.ID, EnvironmentID: group.ID},
		&model.HostCapability{HostID: host.ID, Kind: model.HostCapabilitySSH, Status: model.HostCapabilityReady},
		&model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: f.app.ProjectID, Revision: 1}, &grant} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	result, err := f.service.ListApplicationOperationResources(ctx, f.app.ID)
	data, encodeErr := json.Marshal(result)
	if err != nil || encodeErr != nil || !strings.Contains(string(data), host.ID) || strings.Contains(string(data), group.ID) {
		t.Fatalf("应用候选没有按单台主机授权: %v %v", err, encodeErr)
	}
	definition := &model.WorkflowDeploymentPlan{Name: "已有主机部署", Kind: model.DeploymentPlanScript, TimeoutSeconds: 120, DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentSSH, HostIDs: []string{host.ID}}}
	_, target, err := f.service.deployments.ResolveInlinePlan(ctx, definition, "workflow", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.service.deploymentEnvironmentAvailable(ctx, f.db, *target, "test_assigned_host"); err != nil || !ok {
		t.Fatalf("流水线无法使用已分配的主机: %v", err)
	}
	if err := f.db.Delete(&grant).Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := f.service.deploymentEnvironmentAvailable(ctx, f.db, *target, "test_removed_host"); err != nil || ok {
		t.Fatalf("撤销后流水线目标应不可用: %v", err)
	}
}

func TestApplicationDefaultProjectSuperuserHostsFollowAccountDepartment(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	owner, _ := database.DepartmentScopeFromContext(f.owner)
	department := model.Department{ID: uuid.NewString(), Name: "账号所在部门", IsActive: true}
	host := model.Host{ID: uuid.NewString(), Name: "账号部门主机", DepartmentID: department.ID, Mode: model.HostModeSSH, IsActive: true}
	group := model.Environment{ID: uuid.NewString(), DepartmentID: department.ID, Name: "账号部门主机组", IsActive: true}
	for _, row := range []any{&department, &host, &group, &model.EnvironmentHost{EnvironmentID: group.ID, HostID: host.ID}} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Model(&model.User{}).Where("uuid = ?", owner.UserID).Update("department_id", department.ID).Error; err != nil {
		t.Fatal(err)
	}
	ctx, resource := applicationSuperuserTestAccess(t, f)
	result, err := f.service.ListApplicationOperationResources(resource.DataContext(ctx), f.app.ID)
	if err != nil || len(result.Hosts) != 1 || result.Hosts[0]["id"] != host.ID || len(result.Environments) != 1 || result.Environments[0]["id"] != group.ID {
		t.Fatalf("默认项目执行主机应按账号实际部门筛选: %+v %v", result, err)
	}
}

func TestApplicationOperationCatalogUsesExactReferencesAndSafeFields(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	member := projectReferenceOrdinaryOwner(t, f)
	registry := model.ImageRegistry{ID: uuid.NewString(), Name: "关联仓库", Namespace: "team", Endpoint: "https://registry.example", Username: "hidden-login", CredentialCiphertext: "never-return-registry-secret"}
	hiddenRegistry := model.ImageRegistry{ID: uuid.NewString(), Name: "无关仓库"}
	build := model.BuildPlan{ID: uuid.NewString(), Name: "关联构建", Kind: model.BuildPlanDockerfile, ImageRegistryID: registry.ID}
	hiddenBuild := model.BuildPlan{ID: uuid.NewString(), Name: "无关构建"}
	cluster := model.KubernetesCluster{ID: uuid.NewString(), Name: "准确集群", KubeconfigCiphertext: "never-return-kubeconfig", DefaultNamespace: "apps"}
	environment := model.Environment{ID: uuid.NewString(), Name: "准确环境"}
	hiddenEnvironment := model.Environment{ID: uuid.NewString(), Name: "无关环境"}
	target := model.DeploymentTarget{ID: uuid.NewString(), Name: "应用目标", Platform: model.DeploymentKubernetes, RuntimeID: cluster.ID, EnvironmentID: environment.ID}
	variable := model.DeliveryVariable{ID: uuid.NewString(), Name: "SHARED_USED", Kind: "plain", Usage: "deploy", EnvironmentID: environment.ID, ScopeKey: uuid.NewString()}
	appVariable := model.DeliveryVariable{ID: uuid.NewString(), Name: "APP_CONFIG", Kind: "config_yaml", Usage: "deploy", ApplicationID: f.app.ID, ScopeKey: uuid.NewString(), IsSecret: true, Version: 1}
	hiddenVariable := model.DeliveryVariable{ID: uuid.NewString(), Name: "HIDDEN_GLOBAL", Kind: "plain", Usage: "deploy", ScopeKey: uuid.NewString()}
	otherAppVariable := model.DeliveryVariable{ID: uuid.NewString(), Name: "SHARED_USED", Kind: "plain", Usage: "deploy", ApplicationID: uuid.NewString(), ScopeKey: uuid.NewString()}
	wrongEnvironment := model.DeliveryVariable{ID: uuid.NewString(), Name: "SHARED_USED", Kind: "plain", Usage: "deploy", EnvironmentID: hiddenEnvironment.ID, ScopeKey: uuid.NewString()}
	plan := model.DeploymentPlan{ID: uuid.NewString(), Name: "关联部署", Kind: model.DeploymentPlanKubernetes, DeploymentTargetID: target.ID, ExecutionConfig: &model.DeploymentExecutionConfig{ArtifactBuildPlanID: build.ID, VariableNames: []string{variable.Name}}}
	f.put(t, &registry, &hiddenRegistry, &build, &hiddenBuild, &cluster, &environment, &hiddenEnvironment, &target, &variable, &appVariable, &hiddenVariable, &otherAppVariable, &wrongEnvironment, &plan)
	f.put(t, &model.DeliveryVariableRevision{ID: uuid.NewString(), VariableID: appVariable.ID, Version: 1, Value: "never-return-variable-body", Ciphertext: "never-return-variable-ciphertext"})
	f.save(t, model.WorkflowNodeConfig{DeploymentPlanID: plan.ID})
	if _, err := f.service.ListApplicationOperationResources(f.shared, f.app.ID); !errors.Is(err, access.ErrAccessDelegationDenied) {
		t.Fatalf("已分配的应用也不能读取来源项目资源: %v", err)
	}
	result, err := f.service.ListApplicationOperationResources(member, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.OwnerProjectID != f.app.ProjectID || result.AccessProjectID != f.app.ProjectID || len(result.Repositories) != 1 || len(result.Repositories[0]) != 5 || result.Repositories[0]["project_associated"] != true || len(result.BuildPlans) != 1 || len(result.ImageRegistries) != 1 || len(result.DeploymentPlans) != 1 || len(result.Clusters) != 1 || len(result.Environments) != 1 || len(result.DeliveryVariables) != 2 {
		t.Fatalf("目录未保留准确引用及安全仓库字段: %+v", result)
	}
	encoded, _ := json.Marshal(result)
	for _, forbidden := range []string{hiddenRegistry.ID, hiddenBuild.ID, hiddenEnvironment.ID, hiddenVariable.ID, otherAppVariable.ID, wrongEnvironment.ID, "never-return-", "hidden-login", "clone_url", "credential_id"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("目录泄漏未关联资源或凭据: %s", forbidden)
		}
	}
	allowed, err := f.service.AllowedApplicationResourceIDs(member, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !allowed["deployment_target"][target.ID] || !allowed["image_registry"][registry.ID] || !allowed["delivery_variable"][variable.ID] || allowed["delivery_variable"][wrongEnvironment.ID] {
		t.Fatalf("引用集合错误: %+v", allowed)
	}
	if err := f.db.Where("role_id = ? AND permission IN ?", f.role, []string{"image_registry.read", "delivery_variable.read"}).Delete(&model.RolePermission{}).Error; err != nil {
		t.Fatal(err)
	}
	restricted, err := f.service.ListApplicationOperationResources(member, f.app.ID)
	if err != nil || len(restricted.ImageRegistries) != 0 || len(restricted.DeliveryVariables) != 0 || len(restricted.BuildPlans) != 1 {
		t.Fatalf("未按目标当前权限独立裁剪目录: %+v %v", restricted, err)
	}
	if err := f.db.Delete(&model.ApplicationProjectAssignment{}, "uuid = ?", f.assignment.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ListApplicationOperationResources(f.shared, f.app.ID); !errors.Is(err, access.ErrAccessDelegationDenied) {
		t.Fatalf("撤销后仍能访问目录: %v", err)
	}
}

func TestWorkflowResourcesRejectNestedRemovedReferences(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	member := projectReferenceOrdinaryOwner(t, f)
	registry := model.ImageRegistry{ID: uuid.NewString(), Name: "关联镜像仓库"}
	hidden := model.ImageRegistry{ID: uuid.NewString(), Name: "其他镜像仓库"}
	selectedVar := model.DeliveryVariable{ID: uuid.NewString(), Name: "ALLOWED", Kind: "plain", Usage: "deploy", ScopeKey: uuid.NewString()}
	hiddenVar := model.DeliveryVariable{ID: uuid.NewString(), Name: "HIDDEN", Kind: "plain", Usage: "deploy", ScopeKey: uuid.NewString()}
	config := model.DeliveryVariable{ID: uuid.NewString(), Name: "配置文件", Kind: "config_yaml", Usage: "deploy", ScopeKey: uuid.NewString()}
	f.put(t, &registry, &hidden, &selectedVar, &hiddenVar, &config)
	f.save(t, model.WorkflowNodeConfig{DeploymentRegistryID: registry.ID, VariableNames: []string{selectedVar.Name}, ConfigurationFiles: []model.DeploymentConfigFile{{ID: config.ID, Path: "app.yaml"}}})
	projectReferenceRemove(t, f, "image_registry", hidden.ID)
	projectReferenceRemove(t, f, "delivery_variable", hiddenVar.ID)
	validate := func(c model.WorkflowNodeConfig) error {
		return f.service.validateWorkflowProjectResourceInputs(member, f.app.ID, model.WorkflowNode{}, []model.WorkflowStage{{Tasks: []model.WorkflowNode{{Type: model.WorkflowNodeDeploy, Config: c}}}})
	}
	for _, c := range []model.WorkflowNodeConfig{
		{InlineBuild: &model.BuildPlan{ImageRegistryID: registry.ID, Script: "user inline config"}},
		{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{ExecutionConfig: &model.DeploymentExecutionConfig{DeploymentRegistryID: registry.ID, ConfigurationFiles: []model.DeploymentConfigFile{{ID: config.ID, Path: "settings.yaml"}}}}},
		{VariableNames: []string{selectedVar.Name}},
	} {
		if err := validate(c); err != nil {
			t.Fatalf("已关联资源与新内联参数应可用: %v", err)
		}
	}
	for _, c := range []model.WorkflowNodeConfig{
		{InlineBuild: &model.BuildPlan{ImageRegistryID: hidden.ID}},
		{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{ExecutionConfig: &model.DeploymentExecutionConfig{DeploymentRegistryID: hidden.ID}}},
		{DeploymentOverride: &model.WorkflowDeploymentOverride{DeploymentRegistryID: &hidden.ID}},
		{DeploymentOverride: &model.WorkflowDeploymentOverride{PlanSnapshot: &model.WorkflowDeploymentPlanSnapshot{ExecutionConfig: &model.DeploymentExecutionConfig{ComposeSource: &model.WorkflowComposeSource{Kind: "configuration", ConfigurationID: hiddenVar.ID}}}}},
		{ComposeSource: &model.WorkflowComposeSource{Kind: "configuration", ConfigurationID: hiddenVar.ID}},
		{VariableNames: []string{hiddenVar.Name}},
	} {
		if err := validate(c); !errors.Is(err, ErrApplicationProjectResourceRemoved) {
			t.Fatalf("不得从嵌套参数引入无关资源: %+v err=%v", c, err)
		}
	}
	spoof := access.WithApplicationExecutionAccess(f.shared, access.ApplicationExecutionAccess{ProjectID: f.assignment.TargetProjectID, AssignmentID: f.assignment.ID, ApplicationID: uuid.NewString()})
	if _, err := f.service.AllowedApplicationResourceIDs(spoof, f.app.ID); !errors.Is(err, access.ErrAccessDelegationDenied) {
		t.Fatalf("另一应用的分配不得作为此应用能力: %v", err)
	}
}

func TestApplicationOperationCatalogBatchesReferences(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	count := atomic.Int32{}
	if err := f.db.Callback().Query().After("gorm:query").Register("test:catalog-query-count", func(*gorm.DB) { count.Add(1) }); err != nil {
		t.Fatal(err)
	}
	defer f.db.Callback().Query().Remove("test:catalog-query-count")
	measure := func(n int) int32 {
		plans := make([]model.BuildPlan, 0, n)
		tasks := make([]model.WorkflowNode, 0, n)
		for i := 0; i < n; i++ {
			plan := model.BuildPlan{ID: uuid.NewString(), Name: fmt.Sprintf("plan-%d-%d", n, i), Kind: model.BuildPlanScript}
			plans = append(plans, plan)
			tasks = append(tasks, model.WorkflowNode{ID: plan.ID, Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{BuildPlanID: plan.ID}})
		}
		f.put(t, &plans)
		f.workflow.Stages = []model.WorkflowStage{{Tasks: tasks}}
		if err := f.db.WithContext(f.owner).Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.workflow.ID).Select("stages").Updates(f.workflow).Error; err != nil {
			t.Fatal(err)
		}
		count.Store(0)
		result, err := f.service.ListApplicationOperationResources(f.owner, f.app.ID)
		if err != nil || len(result.BuildPlans) != n {
			t.Fatalf("批量目录读取失败: %v", err)
		}
		return count.Load()
	}
	one, many := measure(1), measure(40)
	if many != one || many > 25 {
		t.Fatalf("目录查询数不能随资源条数增长: one=%d many=%d", one, many)
	}
}

func TestWorkflowVariableNameCannotReadRemovedEnvironmentOverride(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	member := projectReferenceOrdinaryOwner(t, f)
	environment := model.Environment{ID: uuid.NewString(), Name: "应用另一目标环境"}
	global := model.DeliveryVariable{ID: uuid.NewString(), Name: "SHARED_NAME", Kind: "plain", Usage: "build", ScopeKey: uuid.NewString()}
	override := model.DeliveryVariable{ID: uuid.NewString(), Name: global.Name, Kind: "plain", Usage: "build", EnvironmentID: environment.ID, ScopeKey: uuid.NewString()}
	f.put(t, &environment, &global, &override)
	projectReferenceRemove(t, f, "delivery_variable", override.ID)
	f.workflow.Stages = []model.WorkflowStage{{Tasks: []model.WorkflowNode{
		{ID: "global", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{VariableNames: []string{global.Name}}},
		{ID: "environment", Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{VariableEnvironmentID: environment.ID}},
	}}}
	if err := f.db.WithContext(f.owner).Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.workflow.ID).Select("stages").Updates(f.workflow).Error; err != nil {
		t.Fatal(err)
	}
	err := f.service.validateWorkflowProjectResourceInputs(member, f.app.ID, model.WorkflowNode{}, []model.WorkflowStage{{Tasks: []model.WorkflowNode{{Type: model.WorkflowNodeBuild, Config: model.WorkflowNodeConfig{VariableNames: []string{global.Name}, VariableEnvironmentID: environment.ID}}}}})
	if !errors.Is(err, ErrApplicationProjectResourceRemoved) {
		t.Fatalf("已关联全局变量不能授权未关联的同名环境覆盖: %v", err)
	}
}

func TestApplicationOperationCatalogDockerEndpointHasOnlySelectorMetadata(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	host := model.Host{ID: uuid.NewString(), Name: "应用部署主机", Mode: model.HostModeSSH}
	endpoint := model.DockerEndpoint{ID: uuid.NewString(), Name: "应用 Docker", HostID: host.ID, Host: "tcp://private-host:2376", TLSCiphertext: "private-tls", SSHCredentialCiphertext: "private-ssh"}
	hidden := model.DockerEndpoint{ID: uuid.NewString(), Name: "其他 Docker", Host: "tcp://other-host:2376"}
	f.put(t, &host, &endpoint, &hidden)
	f.save(t, model.WorkflowNodeConfig{InlineDeploymentPlan: &model.WorkflowDeploymentPlan{DeploymentTarget: &model.DeploymentTarget{Platform: model.DeploymentDocker, HostID: host.ID, RuntimeID: endpoint.ID}}})
	result, err := f.service.ListApplicationOperationResources(f.owner, f.app.ID)
	if err != nil || len(result.DockerEndpoints) != 1 || len(result.DockerEndpoints[0]) != 4 || result.DockerEndpoints[0]["project_associated"] != true || result.DockerEndpoints[0]["id"] != endpoint.ID {
		t.Fatalf("Docker 目录必须只包含准确目标及必要字段: %+v %v", result.DockerEndpoints, err)
	}
	encoded, _ := json.Marshal(result)
	for _, forbidden := range []string{hidden.ID, "private-tls", "private-ssh", "tcp://"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("Docker 候选泄漏连接信息或无关目标: %s", forbidden)
		}
	}
}

func TestApplicationOperationResourcesKeepRemovedOwnerReferences(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	plan := model.BuildPlan{ID: uuid.NewString(), Name: "应用已有构建方案", Kind: model.BuildPlanScript}
	f.put(t, &plan)
	f.save(t, model.WorkflowNodeConfig{BuildPlanID: plan.ID})
	exclusion := model.ProjectResourceExclusion{ID: uuid.NewString(), ProjectID: f.app.ProjectID, ResourceKind: "build_plan", ResourceID: plan.ID, IsRemoved: true}
	if err := f.db.Create(&exclusion).Error; err != nil {
		t.Fatal(err)
	}
	read := func(want bool) {
		t.Helper()
		result, err := f.service.ListApplicationOperationResources(f.owner, f.app.ID)
		if err != nil || len(result.BuildPlans) != 1 || result.BuildPlans[0]["id"] != plan.ID || result.BuildPlans[0]["project_associated"] != want {
			t.Fatalf("应用引用应保留并准确表达独立入口关联: %+v %v", result.BuildPlans, err)
		}
	}
	read(false)
	scoped := database.WithProjectResourceVisibility(f.owner, database.ProjectResourceVisibility{ProjectID: f.app.ProjectID, Kind: "build_plan", Table: "build_plans"})
	plans, err := f.service.ListBuildPlans(scoped)
	if err != nil || len(plans) != 0 {
		t.Fatalf("应用已有引用不能恢复普通目录访问: %+v %v", plans, err)
	}
	if err := f.db.Model(&exclusion).Update("is_removed", false).Error; err != nil {
		t.Fatal(err)
	}
	read(true)
}
