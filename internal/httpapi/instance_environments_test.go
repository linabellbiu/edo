package httpapi

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
)

func TestApplicationInstanceEnvironmentLifecycle(t *testing.T) {
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(_ *Dependencies, value *gorm.DB) { db = value })
	t.Cleanup(cleanup)
	admin := loginForDepartmentTest(t, router, "admin")
	app := model.Application{ID: "env-app", Name: "env_demo", RepositoryID: "env-repo", IsActive: true}
	for _, row := range []any{&model.GitRepository{ID: app.RepositoryID, Name: "env_repo"}, &app,
		&model.Application{ID: "another", Name: "another_app", RepositoryID: app.RepositoryID}} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	flow := func(id, appID string, task model.WorkflowNodeType, disabled bool) {
		t.Helper()
		w := model.ReleaseWorkflow{ID: id, Name: id, ApplicationID: appID, IsActive: true,
			Stages: []model.WorkflowStage{{ID: "stage", Tasks: []model.WorkflowNode{{ID: "task", Type: task, Disabled: disabled}}}}}
		if err := db.Create(&w).Error; err != nil {
			t.Fatal(err)
		}
	}
	flow("prod", app.ID, model.WorkflowNodeDeploy, false)
	flow("qa", app.ID, model.WorkflowNodeDeploy, false)
	flow("smoke", app.ID, model.WorkflowNodeDeploy, false)
	flow("ci", app.ID, model.WorkflowNodeBuild, false)
	flow("disabled", app.ID, model.WorkflowNodeDeploy, true)
	flow("foreign", "another", model.WorkflowNodeDeploy, false)

	const path = "/api/v1/applications/env-app/instance-environments"
	check := func(actor *http.Cookie, body any, want int) model.InstanceEnvironmentSettings {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPut
		}
		res := performJSONRequest(t, router, method, path, body, actor)
		if res.Code != want {
			t.Fatalf("%s: %d 预期 %d %s", method, res.Code, want, res.Body)
		}
		var settings model.InstanceEnvironmentSettings
		if want == http.StatusOK {
			if err := json.Unmarshal(res.Body.Bytes(), &settings); err != nil || settings.Environments == nil {
				t.Fatal("实例环境缺少列表", err)
			}
		}
		return settings
	}
	initial := check(admin, nil, 200)
	if initial.Revision != 0 || len(initial.Environments) != 0 {
		t.Fatal("未配置的应用不应隐式建立环境")
	}
	body := model.InstanceEnvironmentSettings{Environments: []model.InstanceEnvironment{
		{Name: "生产", WorkflowIDs: []string{"prod"}},
		{Name: "测试", WorkflowIDs: []string{"qa", "smoke"}},
		{Name: "开发", WorkflowIDs: []string{}},
	}}
	saved := check(admin, body, 200)
	if saved.Revision != 1 || !reflect.DeepEqual(saved.Environments, body.Environments) || !reflect.DeepEqual(saved, check(admin, nil, 200)) {
		t.Fatal("重新打开应用后环境绑定发生变化", saved)
	}
	check(admin, body, 409)
	check(admin, map[string]any{"revision": 1}, 400)
	for _, invalid := range []string{"foreign", "ci", "disabled", "unknown", "prod"} {
		bad := model.InstanceEnvironmentSettings{Revision: 1, Environments: []model.InstanceEnvironment{body.Environments[0], {Name: "开发", WorkflowIDs: []string{invalid}}}}
		check(admin, bad, 400)
	}
	check(admin, model.InstanceEnvironmentSettings{Revision: 1, Environments: []model.InstanceEnvironment{{Name: "Dev"}, {Name: " dev "}}}, 400)
	readRole := createRoleForHTTPTest(t, router, admin, "env-reader", []string{"application.read", "deployment.read"})
	createUserForHTTPTest(t, router, admin, "env-reader", "", []string{readRole})
	reader := loginForDepartmentTest(t, router, "env-reader")
	if !reflect.DeepEqual(check(reader, nil, 200), saved) {
		t.Fatal("实例读取范围不一致")
	}
	check(reader, saved, 403)

	changed := model.InstanceEnvironmentSettings{Revision: saved.Revision, Environments: []model.InstanceEnvironment{
		{Name: "开发", WorkflowIDs: []string{"qa"}}, {Name: "生产", WorkflowIDs: []string{"prod"}},
	}}
	check(admin, changed, 200)
	if res := performJSONRequest(t, router, http.MethodDelete, "/api/v1/applications/env-app/workflows/qa", nil, admin); res.Code != http.StatusOK && res.Code != http.StatusNoContent {
		t.Fatalf("删除流水线 %d %s", res.Code, res.Body)
	}
	clean := check(admin, nil, 200)
	if clean.Revision != 3 || len(clean.Environments) != 2 || len(clean.Environments[0].WorkflowIDs) != 0 || !reflect.DeepEqual(clean.Environments[1], body.Environments[0]) {
		t.Fatalf("删除流水线未解除准确绑定 %+v", clean)
	}
	check(admin, model.InstanceEnvironmentSettings{Revision: clean.Revision, Environments: []model.InstanceEnvironment{}}, 200)
	var flows int64
	if err := db.Model(&model.ReleaseWorkflow{}).Where("uuid IN ?", []string{"prod", "smoke"}).Count(&flows).Error; err != nil || flows != 2 {
		t.Fatal("删除环境不得删除流水线", err)
	}
	other := createOrdinaryProjectForHTTPTest(t, router, admin, "其他项目", database.DefaultDepartmentID)
	testProjectScopes.Store(admin.Value, other)
	check(admin, nil, 404)
	check(admin, body, 404)
}
