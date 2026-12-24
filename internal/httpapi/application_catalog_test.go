package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"edo/internal/model"
	"edo/internal/pipeline"
)

func TestSharedApplicationOperationResourcesHTTPFiltersReferencesAndCurrentPermissions(t *testing.T) {
	f, admin, ownerProject := newApplicationSharingFixture(t)
	ownerContext := sharedApplicationInputContext(f, ownerProject)
	permissions := []string{"application.read", "repository.read", "build_plan.read", "image_registry.read"}
	role := createRoleForHTTPTest(t, f.router, admin, "application-operation-catalog", permissions)
	// 角色是全局权限集合：替换用户的角色，才能验证撤权后目录立即收敛。
	if err := f.deps.Access.SetUserRoles(context.Background(), f.user.ID, []string{role}); err != nil {
		t.Fatal(err)
	}
	repositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "catalog-http-selected-repository")
	hiddenRepositoryID := createRepositoryForDepartmentTest(t, f.router, admin, "catalog-http-hidden-repository")
	appID := createApplicationForDepartmentTest(t, f.router, admin, "catalog_http_application", repositoryID)
	var builds []*model.BuildPlan
	var registries []*model.ImageRegistry
	for _, name := range []string{"目录关联", "目录无关"} {
		registry, err := f.deps.Pipelines.CreateRegistry(ownerContext, f.admin.ID, pipeline.RegistryInput{
			Name: name + "镜像仓库", Provider: model.RegistryGeneric, Endpoint: "https://registry.example.invalid", Namespace: "team", Username: "never-return-registry-login",
		})
		if err != nil {
			t.Fatal(err)
		}
		build, err := f.deps.Pipelines.CreateBuildPlan(ownerContext, f.admin.ID, pipeline.BuildPlanInput{
			Name: name + "构建方案", Kind: model.BuildPlanDockerfile, DockerfilePath: "Dockerfile", ContextPath: ".", ImageRegistryID: registry.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		registries = append(registries, registry)
		builds = append(builds, build)
	}
	saveApplicationInputReferences(t, f, ownerContext, appID, model.WorkflowNodeConfig{BuildPlanID: builds[0].ID})
	assignApplicationInputFixture(t, f, ownerContext, appID)
	path := "/applications/" + appID + "/operation-resources"
	_, source := newSourceApplicationMember(t, f, admin, role)
	read := func() pipeline.ApplicationOperationResources {
		t.Helper()
		target := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, path, f.project.ID, nil)
		if target.Code != http.StatusNotFound || strings.Contains(target.Body.String(), repositoryID) || strings.Contains(target.Body.String(), builds[0].ID) {
			t.Fatalf("分配应用不应公开来源项目资源: %d %s", target.Code, target.Body.String())
		}
		response := deliveryVariableProjectRequest(t, f, source, http.MethodGet, path, ownerProject, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("应用操作目录读取失败: %d %s", response.Code, response.Body.String())
		}
		for _, hidden := range []string{hiddenRepositoryID, registries[1].ID, builds[1].ID, "never-return-registry-login", "clone_url", "credential_id"} {
			if strings.Contains(response.Body.String(), hidden) {
				t.Fatalf("目录泄漏无关资源或仓库管理信息: %s", hidden)
			}
		}
		var result pipeline.ApplicationOperationResources
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.ApplicationID != appID || result.OwnerProjectID != ownerProject || result.AccessProjectID != ownerProject {
			t.Fatalf("应用原归属和访问项目元数据错误: %+v", result)
		}
		if len(result.Repositories) != 1 || result.Repositories[0]["id"] != repositoryID || len(result.Repositories[0]) != 5 || result.Repositories[0]["project_associated"] != true {
			t.Fatalf("代码仓库候选只能包含准确应用仓库的安全字段及当前项目关联状态: %+v", result.Repositories)
		}
		for _, field := range []string{"id", "name", "provider", "default_branch", "project_associated"} {
			if _, exists := result.Repositories[0][field]; !exists {
				t.Fatalf("仓库候选缺少字段 %s", field)
			}
		}
		if len(result.BuildPlans) != 1 || result.BuildPlans[0]["id"] != builds[0].ID {
			t.Fatalf("构建方案目录未按应用引用限定: %+v", result.BuildPlans)
		}
		return result
	}
	result := read()
	if len(result.ImageRegistries) != 1 || result.ImageRegistries[0]["id"] != registries[0].ID {
		t.Fatalf("没有解析构建方案关联的镜像仓库: %+v", result.ImageRegistries)
	}
	permissions = []string{"application.read", "repository.read", "build_plan.read"}
	if _, err := f.deps.Access.UpdateRolePermissions(context.Background(), role, permissions); err != nil {
		t.Fatal(err)
	}
	result = read()
	if result.ImageRegistries == nil || len(result.ImageRegistries) != 0 {
		t.Fatalf("撤销镜像仓库读取权限后必须立即返回空候选: %+v", result.ImageRegistries)
	}
	if _, err := f.deps.Access.UpdateRolePermissions(context.Background(), role, []string{"repository.read", "build_plan.read"}); err != nil {
		t.Fatal(err)
	}
	response := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodGet, path, f.project.ID, nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("无应用读取权限时必须拒绝整个应用目录: %d %s", response.Code, response.Body.String())
	}
}
