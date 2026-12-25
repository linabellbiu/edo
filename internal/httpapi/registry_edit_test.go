package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"edo/internal/model"
	"edo/internal/pipeline"
)

func TestRegistryEditHTTPRequiresUpdateAndReturnsSafeVersion(t *testing.T) {
	f := newStreamBoundaryFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	registry, err := f.deps.Pipelines.CreateRegistry(f.scope(), f.user.ID, pipeline.RegistryInput{
		Name: "仓库编辑", Provider: model.RegistryGeneric, Endpoint: "https://registry.example", Namespace: "team",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/image-registries/" + registry.ID
	payload := map[string]any{
		"name": registry.Name, "provider": registry.Provider, "endpoint": registry.Endpoint,
		"username": "robot", "credential": "fixture-replacement", "namespace": "new-team",
		"expected_updated_at": registry.UpdatedAt,
	}
	role := createRoleForHTTPTest(t, f.router, admin, "registry-creator", []string{"image_registry.read", "image_registry.create"})
	f.setRoles(t, role)
	put := func(cookie *http.Cookie) (int, string) {
		response := deliveryVariableProjectRequest(t, f, cookie, http.MethodPut, path, f.project.ID, payload)
		return response.Code, response.Body.String()
	}
	if status, _ := put(f.cookie); status != http.StatusForbidden {
		t.Fatalf("只有创建权限不能编辑仓库，实际状态码 %d", status)
	}
	status, body := put(admin)
	var result struct {
		Registry imageRegistryResponse `json:"image_registry"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &result) != nil || result.Registry.ID != registry.ID ||
		result.Registry.Namespace != "new-team" || !result.Registry.HasCredential || !result.Registry.UpdatedAt.After(registry.UpdatedAt) {
		t.Fatalf("未正确返回已保存的仓库版本，状态码 %d", status)
	}
	if strings.Contains(body, "fixture-replacement") || strings.Contains(body, "credential_ciphertext") {
		t.Fatal("响应不得包含仓库凭据或密文")
	}
	if status, _ := put(admin); status != http.StatusConflict {
		t.Fatalf("过期版本应返回冲突，实际状态码 %d", status)
	}
}
