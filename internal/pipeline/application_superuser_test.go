package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
)

func applicationSuperuserTestAccess(t *testing.T, f *applicationCatalogFixture) (context.Context, ApplicationResourceAccess) {
	t.Helper()
	owner, _ := database.DepartmentScopeFromContext(f.owner)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: owner.UserID, ProjectID: f.assignment.TargetProjectID, DepartmentID: owner.DepartmentID})
	if _, err := f.service.ResolveApplicationResourceAccess(ctx, f.app.ID); !errors.Is(err, ErrApplicationNotFound) {
		t.Fatalf("超管未切换项目时不得通过应用编号跨项目访问：%v", err)
	}
	owner.AllDepartments = true
	ctx = database.WithDepartmentScope(t.Context(), owner)
	resource, err := f.service.ResolveApplicationResourceAccess(ctx, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !resource.Superuser || resource.OwnerProjectID != f.app.ProjectID || resource.AccessProjectID != f.app.ProjectID {
		t.Fatalf("超管访问不应依赖普通项目分配：%+v", resource)
	}
	return ctx, resource
}

func TestApplicationSuperuserReadsOwnerCatalogWithoutAssignment(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	if err := f.db.Delete(&model.ApplicationProjectAssignment{}, "uuid = ?", f.assignment.ID).Error; err != nil {
		t.Fatal(err)
	}
	ctx, resource := applicationSuperuserTestAccess(t, f)
	data := resource.DataContext(ctx)
	scope, _ := database.DepartmentScopeFromContext(data)
	if scope.ProjectID != f.app.ProjectID || scope.DepartmentID != f.app.DepartmentID || access.ApplicationExecutionAccessFromContext(data) != (access.ApplicationExecutionAccess{}) {
		t.Fatalf("超管应切换到应用原项目且不附带普通分配：%+v", scope)
	}
	ownerRepository := model.GitRepository{ID: uuid.NewString(), Name: "未关联的原项目仓库"}
	ownerBuild := model.BuildPlan{ID: uuid.NewString(), Name: "未关联的原项目构建"}
	ownerRegistry := model.ImageRegistry{ID: uuid.NewString(), Name: "未关联的原项目镜像仓库"}
	ownerPlan := model.DeploymentPlan{ID: uuid.NewString(), Name: "未关联的原项目部署方案"}
	ownerEnvironment := model.Environment{ID: uuid.NewString(), Name: "未关联的原项目环境"}
	ownerCluster := model.KubernetesCluster{ID: uuid.NewString(), Name: "未关联的原项目集群"}
	ownerVariable := model.DeliveryVariable{ID: uuid.NewString(), Name: "OWNER_VARIABLE", Kind: "plain", Usage: "deploy", ScopeKey: uuid.NewString()}
	ownerDatabase := model.ApplicationDatabase{ID: uuid.NewString(), Name: "应用原数据库", ApplicationID: f.app.ID, Driver: model.ApplicationDatabaseDriver}
	legacyDatabase := model.ApplicationDatabase{ID: uuid.NewString(), Name: "旧数据库", ApplicationID: f.app.ID, Driver: "unsupported"}
	ownerHost := model.Host{ID: uuid.NewString(), Name: "未关联的原项目主机", Mode: model.HostModeSSH}
	ownerChannel := model.NotificationChannel{ID: uuid.NewString(), Name: "未关联的原项目通知"}
	ownerDocker := model.DockerEndpoint{ID: uuid.NewString(), Name: "未关联的原项目Docker", Host: "unix:///owner.sock"}
	f.put(t, &ownerRepository, &ownerBuild, &ownerRegistry, &ownerPlan, &ownerEnvironment, &ownerCluster, &ownerVariable, &ownerDatabase, &legacyDatabase, &ownerHost, &ownerChannel, &ownerDocker)
	// 基础设施按部门共享，访问项目同部门的主机与集群仍是合法候选；业务资源继续按原项目隔离。
	sharedGroup := model.Environment{ID: uuid.NewString(), Name: "department-shared-group"}
	sharedCluster := model.KubernetesCluster{ID: uuid.NewString(), Name: "department-shared-cluster"}
	sharedHost := model.Host{ID: uuid.NewString(), Name: "department-shared-host", Mode: model.HostModeSSH}
	sharedDocker := model.DockerEndpoint{ID: uuid.NewString(), Name: "department-shared-docker", Host: "unix:///shared.sock"}
	targetRows := []any{
		&model.GitRepository{ID: uuid.NewString(), Name: "target-only-repository"},
		&model.BuildPlan{ID: uuid.NewString(), Name: "target-only-build"},
		&model.ImageRegistry{ID: uuid.NewString(), Name: "target-only-registry"},
		&model.DeploymentPlan{ID: uuid.NewString(), Name: "target-only-plan"},
		&sharedGroup,
		&sharedCluster,
		&model.DeliveryVariable{ID: uuid.NewString(), Name: "target-only-variable", Kind: "plain", Usage: "deploy", ScopeKey: uuid.NewString()},
		&sharedHost,
		&model.NotificationChannel{ID: uuid.NewString(), Name: "target-only-channel"},
		&sharedDocker,
	}
	target := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: scope.UserID, ProjectID: f.assignment.TargetProjectID, DepartmentID: scope.DepartmentID})
	if f.service.CheckApplicationResourceAccess(target, resource, "application.delete") {
		t.Fatal("切换到其他项目后旧访问证明应当失效")
	}
	for _, row := range targetRows {
		if err := f.db.WithContext(target).Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	result, err := f.service.ListApplicationOperationResources(data, f.app.ID)
	if err != nil || result.OwnerProjectID != f.app.ProjectID || result.AccessProjectID != f.app.ProjectID {
		t.Fatalf("超管读取原项目完整候选失败：%+v %v", result, err)
	}
	for _, group := range []struct {
		name string
		id   string
		rows []map[string]any
	}{
		{"仓库", ownerRepository.ID, result.Repositories}, {"构建方案", ownerBuild.ID, result.BuildPlans},
		{"镜像仓库", ownerRegistry.ID, result.ImageRegistries}, {"部署方案", ownerPlan.ID, result.DeploymentPlans},
		{"环境", ownerEnvironment.ID, result.Environments}, {"集群", ownerCluster.ID, result.Clusters},
		{"变量", ownerVariable.ID, result.DeliveryVariables}, {"应用数据库", ownerDatabase.ID, result.Databases},
		{"主机", ownerHost.ID, result.Hosts}, {"通知", ownerChannel.ID, result.NotificationChannels},
		{"Docker", ownerDocker.ID, result.DockerEndpoints},
	} {
		found := false
		for _, row := range group.rows {
			found = found || row["id"] == group.id
		}
		if !found {
			t.Errorf("超管应能选择未关联的原项目%s：%+v", group.name, group.rows)
		}
	}
	for _, row := range result.Databases {
		if row["id"] == legacyDatabase.ID {
			t.Fatal("超管的应用数据库候选中不能包含已停用的驱动")
		}
	}
	for _, shared := range []struct {
		id   string
		rows []map[string]any
	}{{sharedGroup.ID, result.Environments}, {sharedCluster.ID, result.Clusters}, {sharedHost.ID, result.Hosts}, {sharedDocker.ID, result.DockerEndpoints}} {
		found := false
		for _, row := range shared.rows {
			found = found || row["id"] == shared.id
		}
		if !found {
			t.Errorf("同部门基础设施不应因项目不同而隐藏：%s", shared.id)
		}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "target-only-") {
		t.Fatalf("应用操作候选不能混入访问项目的资源：%s", encoded)
	}
	if !f.service.CheckApplicationResourceAccess(ctx, resource, "application.delete") {
		t.Fatal("超管切换到所属项目后应具有应用删除权限")
	}
}

func TestApplicationSuperuserMutationKeepsOwnershipAndRejectsStaleIdentity(t *testing.T) {
	for _, change := range []string{"有效超管", "撤销超管", "停用账户", "身份版本变化"} {
		t.Run(change, func(t *testing.T) {
			f := newApplicationCatalogFixture(t)
			ctx, resource := applicationSuperuserTestAccess(t, f)
			data := resource.DataContext(ctx)
			if err := f.db.WithContext(f.owner).Model(&model.Application{}).Where("uuid = ?", f.app.ID).Update("is_active", false).Error; err != nil {
				t.Fatal(err)
			}
			owner, _ := database.DepartmentScopeFromContext(f.owner)
			values := map[string]any{}
			switch change {
			case "撤销超管":
				values["is_superuser"] = false
			case "停用账户":
				values["is_active"] = false
			case "身份版本变化":
				values["auth_version"] = gorm.Expr("auth_version + 1")
			}
			if len(values) > 0 {
				if err := f.db.Model(&model.User{}).Where("uuid = ?", owner.UserID).Updates(values).Error; err != nil {
					t.Fatal(err)
				}
			}
			err := f.service.SetApplicationActive(data, f.app.ID, true)
			if change == "有效超管" && err != nil || change != "有效超管" && !errors.Is(err, cicd.ErrExecutionAuthorization) {
				t.Fatalf("应用修改未按数据库中的当前超管身份处理：%v", err)
			}
			var stored model.Application
			if err := f.db.First(&stored, "uuid = ?", f.app.ID).Error; err != nil || stored.ProjectID != f.app.ProjectID || stored.DepartmentID != f.app.DepartmentID || stored.IsActive != (change == "有效超管") {
				t.Fatalf("修改状态不应迁移归属，失效身份不得写入：%+v %v", stored, err)
			}
			if change != "有效超管" {
				if f.service.CheckApplicationResourceAccess(ctx, resource, "application.delete") {
					t.Fatal("旧超管访问证明不能保留权限")
				}
				if _, err := f.service.ListApplicationOperationResources(data, f.app.ID); !errors.Is(err, access.ErrAccessDelegationDenied) {
					t.Fatalf("旧超管访问证明不能继续读取原项目候选：%v", err)
				}
			}
		})
	}
}

func TestApplicationSuperuserRunUsesOwnerWithoutAssignmentGrant(t *testing.T) {
	f := newApplicationCatalogFixture(t)
	ctx, resource := applicationSuperuserTestAccess(t, f)
	f.put(t, &model.ApplicationRepository{ID: uuid.NewString(), ApplicationID: f.app.ID, RepositoryID: f.repoID})
	f.workflow.SchemaVersion = model.WorkflowSchemaVersion
	f.workflow.IsActive = true
	f.workflow.Source = model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger, Config: model.WorkflowNodeConfig{Branch: "main", Events: []string{"manual"}}}
	f.workflow.Stages = []model.WorkflowStage{{ID: "build", Tasks: []model.WorkflowNode{{ID: "task", Type: model.WorkflowNodeShell, Config: model.WorkflowNodeConfig{Script: "printf hello", RuntimeImage: model.DefaultRuntimeImage}}}}}
	if err := f.db.WithContext(f.owner).Model(&model.ReleaseWorkflow{}).Where("uuid = ?", f.workflow.ID).Select("schema_version", "is_active", "source", "stages").Updates(f.workflow).Error; err != nil {
		t.Fatal(err)
	}
	owner, _ := database.DepartmentScopeFromContext(f.owner)
	run, err := f.service.PrepareWorkflowRun(resource.DataContext(ctx), f.app.ID, f.workflow.ID, owner.UserID)
	if err != nil || run == nil {
		t.Fatalf("超管切换到所属项目后应可创建待选版本运行：%+v %v", run, err)
	}
	if run.ProjectID != f.app.ProjectID || run.DepartmentID != f.app.DepartmentID || run.CreatedBy != owner.UserID || run.AccessProjectID != "" || run.ApplicationProjectAssignmentID != "" {
		t.Fatalf("超管运行应沿用原项目且不依赖普通分配：%+v", run)
	}
	var stored model.PipelineRun
	if err := f.db.First(&stored, "uuid = ?", run.ID).Error; err != nil || stored.ProjectID != f.app.ProjectID || stored.AccessProjectID != "" || stored.ApplicationProjectAssignmentID != "" {
		t.Fatalf("超管运行的持久化归属或授权来源错误：%+v %v", stored, err)
	}
}
