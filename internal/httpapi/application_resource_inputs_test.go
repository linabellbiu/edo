package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"

	"edo/internal/applicationassignment"
	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/pipeline"
)

func sharedApplicationInputContext(f *streamBoundaryFixture, project string) context.Context {
	return database.WithDepartmentScope(context.Background(), database.DepartmentScope{
		UserID: f.admin.ID, ProjectID: project, DepartmentID: f.admin.DepartmentID,
	})
}

func assignApplicationInputFixture(t *testing.T, f *streamBoundaryFixture, ownerContext context.Context, appID string) applicationassignment.Snapshot {
	t.Helper()
	before, err := f.deps.ApplicationAssignments.Get(ownerContext, appID, f.admin)
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := f.deps.ApplicationAssignments.Set(ownerContext, appID, f.admin, applicationassignment.Input{
		ProjectIDs: []string{f.project.ID}, Revision: before.Revision, Audit: recordApplicationInputAssignment,
	})
	if err != nil {
		t.Fatal(err)
	}
	return after
}

func recordApplicationInputAssignment(*gorm.DB, applicationassignment.Change) error { return nil }

func saveApplicationInputReferences(t *testing.T, f *streamBoundaryFixture, ctx context.Context, appID string, config model.WorkflowNodeConfig) {
	t.Helper()
	workflow, err := f.deps.Pipelines.GetWorkflow(ctx, appID)
	if err != nil {
		t.Fatal(err)
	}
	stages := []model.WorkflowStage{{ID: "deployment", Name: "部署", Tasks: []model.WorkflowNode{{
		ID: "deploy", Name: "部署", Type: model.WorkflowNodeDeploy, Config: config,
	}}}}
	if err := f.db.WithContext(ctx).Model(&model.ReleaseWorkflow{}).Where("uuid = ?", workflow.Workflow.ID).
		Select("stages").Updates(model.ReleaseWorkflow{Stages: stages}).Error; err != nil {
		t.Fatal(err)
	}
}

func grantApplicationInputPermissions(t *testing.T, f *streamBoundaryFixture, admin *http.Cookie, permissions []string) {
	t.Helper()
	role := createRoleForHTTPTest(t, f.router, admin, "shared-input-operator", permissions)
	if err := grantProjectRole(context.Background(), f.deps.Access, f.admin, f.project.ID, f.user.ID, role); err != nil {
		t.Fatal(err)
	}
}

func TestSharedApplicationRegistryOptionsStayWithinAssociatedResources(t *testing.T) {
	f, admin, ownerProject := newApplicationSharingFixture(t)
	ownerContext := sharedApplicationInputContext(f, ownerProject)
	repositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "input-bound-registry-repository")
	appID := createApplicationForDepartmentTest(t, f.router, admin, "input_bound_registry", repositoryID)
	grantApplicationInputPermissions(t, f, admin, []string{"application.read", "workflow.read", "image_registry.read", "image_registry.execute"})
	var calls atomic.Int32
	registryServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/":
			w.WriteHeader(http.StatusOK)
		case "/v2/team/app/tags/list":
			_, _ = w.Write([]byte(`{"name":"team/app","tags":["v1","v2"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(registryServer.Close)
	registries := make([]*model.ImageRegistry, 0, 2)
	for _, name := range []string{"应用关联镜像仓库", "应用未关联镜像仓库"} {
		registry, err := f.deps.Pipelines.CreateRegistry(ownerContext, f.admin.ID, pipeline.RegistryInput{
			Name: name, Provider: model.RegistryGeneric, Endpoint: registryServer.URL, Namespace: "team", AllowInsecureHTTP: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		registries = append(registries, registry)
	}
	saveApplicationInputReferences(t, f, ownerContext, appID, model.WorkflowNodeConfig{DeploymentRegistryID: registries[0].ID})
	assignment := assignApplicationInputFixture(t, f, ownerContext, appID)
	path := "/applications/" + appID + "/image-registries/"
	request := func(registryID string) *httptest.ResponseRecorder {
		return deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, path+registryID+"/deployment-options?image=app", f.project.ID, nil)
	}
	before := calls.Load()
	response := request(registries[0].ID)
	if response.Code != http.StatusNotFound || calls.Load() != before {
		t.Fatalf("已分配应用不能在目标项目访问来源镜像仓库: %d %s", response.Code, response.Body.String())
	}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodGet, path+registries[0].ID+"/deployment-options?image=app", ownerProject, nil)
	var body struct {
		Options []string `json:"options"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil || strings.Join(body.Options, ",") != "v1,v2" {
		t.Fatalf("关联镜像仓库候选未可用: %d %s", response.Code, response.Body.String())
	}
	before = calls.Load()
	response = request(registries[1].ID)
	if response.Code != http.StatusNotFound || calls.Load() != before {
		t.Fatalf("未关联镜像仓库不得触发上游访问: %d %s calls=%d", response.Code, response.Body.String(), calls.Load()-before)
	}
	response = deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, "/image-registries/"+registries[0].ID+"/deployment-options?image=app", f.project.ID, nil)
	if response.Code == http.StatusOK || calls.Load() != before {
		t.Fatalf("普通目录不得借用分配应用的原项目范围: %d %s", response.Code, response.Body.String())
	}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodGet, "/image-registries/"+registries[1].ID+"/deployment-options?image=app", ownerProject, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("原项目候选读取行为应保留: %d %s", response.Code, response.Body.String())
	}
	if _, _, err := f.deps.ApplicationAssignments.Set(ownerContext, appID, f.admin, applicationassignment.Input{
		ProjectIDs: []string{}, Revision: assignment.Revision, Audit: recordApplicationInputAssignment,
	}); err != nil {
		t.Fatal(err)
	}
	before = calls.Load()
	response = request(registries[0].ID)
	if response.Code != http.StatusNotFound || calls.Load() != before {
		t.Fatalf("撤销分配后不得继续读取候选: %d %s", response.Code, response.Body.String())
	}
}

func TestSharedApplicationComposeSourcesStayWithinAssociatedResources(t *testing.T) {
	f, admin, ownerProject := newApplicationSharingFixture(t)
	ownerContext := sharedApplicationInputContext(f, ownerProject)
	repositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "input-bound-compose-repository")
	appID := createApplicationForDepartmentTest(t, f.router, admin, "input_bound_compose", repositoryID)
	grantApplicationInputPermissions(t, f, admin, []string{"application.read", "workflow.read", "pipeline_run.execute", "delivery_variable.execute", "repository.read"})
	content := "services:\n  api:\n    image: sample:1\n"
	variables := make([]*cicd.VariableView, 0, 2)
	for _, name := range []string{"selected-compose.yaml", "hidden-compose.yaml"} {
		variable, err := f.deps.Pipelines.Delivery().SaveVariable(ownerContext, f.admin.ID, "", cicd.VariableInput{
			Name: name, Kind: "config_yaml", Usage: "deploy", Value: &content, IsActive: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		variables = append(variables, variable)
	}
	environments := []model.Environment{{ID: "selected-compose-environment", Name: "已关联环境", IsActive: true}, {ID: "hidden-compose-environment", Name: "未关联环境", IsActive: true}}
	if err := f.db.WithContext(ownerContext).Create(&environments).Error; err != nil {
		t.Fatal(err)
	}
	source := &model.WorkflowComposeSource{Kind: "configuration", ConfigurationID: variables[0].ID}
	saveApplicationInputReferences(t, f, ownerContext, appID, model.WorkflowNodeConfig{ComposeSource: source, VariableEnvironmentID: environments[0].ID})
	assignment := assignApplicationInputFixture(t, f, ownerContext, appID)
	path := "/applications/" + appID + "/compose-services"
	input := func(configurationID, environmentID string) map[string]any {
		return map[string]any{"source": map[string]string{"kind": "configuration", "configuration_id": configurationID}, "environment_id": environmentID}
	}
	response := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPost, path, f.project.ID, input(variables[0].ID, environments[0].ID))
	if response.Code != http.StatusNotFound {
		t.Fatalf("已分配应用不应公开来源项目的 Compose 配置: %d %s", response.Code, response.Body.String())
	}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodPost, path, ownerProject, input(variables[0].ID, environments[0].ID))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"api"`) || strings.Contains(response.Body.String(), "sample:1") {
		t.Fatalf("已关联的 Compose 配置应只返回服务名称: %d %s", response.Code, response.Body.String())
	}
	for _, payload := range []map[string]any{input(variables[1].ID, environments[0].ID), input(variables[0].ID, environments[1].ID)} {
		response = deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPost, path, f.project.ID, payload)
		if response.Code != http.StatusNotFound {
			t.Fatalf("未关联配置或环境必须拒绝: %d %s", response.Code, response.Body.String())
		}
	}
	response = deliveryVariableProjectRequest(t, f, admin, http.MethodPost, path, ownerProject, input(variables[1].ID, environments[1].ID))
	if response.Code != http.StatusOK {
		t.Fatalf("原项目 Compose 配置读取行为应保留: %d %s", response.Code, response.Body.String())
	}
	response = deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPost, "/workflows/compose-services", f.project.ID, map[string]any{"content": content})
	if response.Code != http.StatusOK {
		t.Fatalf("通用正文解析不应受到应用范围影响: %d %s", response.Code, response.Body.String())
	}
	if _, _, err := f.deps.ApplicationAssignments.Set(ownerContext, appID, f.admin, applicationassignment.Input{ProjectIDs: []string{}, Revision: assignment.Revision, Audit: recordApplicationInputAssignment}); err != nil {
		t.Fatal(err)
	}
	response = deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPost, "/applications/"+appID+"/compose-file", f.project.ID, map[string]any{})
	if response.Code != http.StatusNotFound {
		t.Fatalf("撤销后不得检测原项目仓库: %d %s", response.Code, response.Body.String())
	}
}
