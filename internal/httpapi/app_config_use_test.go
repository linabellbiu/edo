package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
)

// 主机组和应用决定部署引用范围，配置目录的授权单位是项目。
func TestAppConfigProjectCatalogAndRoleActions(t *testing.T) {
	f := newDeliveryVariableProjectFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	project, dept := f.project.ID, f.project.DepartmentID
	otherDept := createDepartmentForHTTPTest(t, f.router, admin, "配置联调外部部门")
	otherProject := createOrdinaryProjectForHTTPTest(t, f.router, admin, "配置联调外部项目", otherDept)
	repo := model.GitRepository{ID: uuid.NewString(), ProjectID: project, DepartmentID: dept, Name: "配置目录测试仓库", CloneURL: "https://example.test/app.git"}
	if err := f.db.WithContext(f.scope()).Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	const list = "/delivery-variables"
	const marker = "synthetic-secret-for-config-test"
	var revisions []string
	expected := map[string]model.DeliveryVariable{}
	for _, key := range []string{"first", "second"} {
		app := model.Application{ID: uuid.NewString(), RepositoryID: repo.ID, Name: "demo_" + key, ProjectID: project, DepartmentID: dept}
		group := model.Environment{ID: uuid.NewString(), Name: "group_" + key, ProjectID: project, DepartmentID: dept}
		for _, row := range []any{&app, &group} {
			if err := f.db.WithContext(f.scope()).Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		for _, input := range []cicd.VariableInput{
			{Name: "settings.yaml", Kind: "config_yaml", Value: new("mode: " + key)},
			{Name: "private.env", Kind: "config_env", Value: new("QA_MARKER=" + marker + key), IsSecret: true},
		} {
			input.ApplicationID, input.EnvironmentID = app.ID, group.ID
			input.Usage, input.IsActive = "deploy", true
			res := deliveryVariableProjectRequest(t, f, f.cookie, http.MethodPost, list, project, input)
			var body struct {
				Variable model.DeliveryVariable `json:"variable"`
			}
			if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &body) != nil || body.Variable.ID == "" || bytes.Contains(res.Body.Bytes(), []byte(marker)) {
				t.Fatalf("配置保存结果或隐藏状态不正确 %d", res.Code)
			}
			row := body.Variable
			if row.ApplicationID != app.ID || row.EnvironmentID != group.ID || row.IsSecret != input.IsSecret {
				t.Fatal("保存后配置的应用、主机组或加密状态不正确")
			}
			expected[row.ID] = row
			if input.IsSecret {
				revisions = append(revisions, list+"/"+row.ID+"/revisions/1")
			}
		}
	}
	reader := []string{"delivery_variable.read"}
	reveal := []string{"delivery_variable.read", "delivery_variable.reveal"}
	outside := []string{"delivery_variable.read", "delivery_variable.reveal", "delivery_variable.execute", "pipeline_run.execute"}
	for _, tc := range []struct {
		name, department, membership string
		codes                        []string
		read, show, execute          bool
	}{
		{"reader", dept, project, reader, true, false, false},
		{"publisher", dept, project, []string{"delivery_variable.execute", "pipeline_run.execute"}, false, false, true},
		{"reviewer", dept, project, reveal, true, true, false},
		{"nonmember", dept, otherProject, outside, false, false, false},
		{"external", otherDept, otherProject, outside, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := "config-" + tc.name
			role := createRoleForHTTPTest(t, f.router, admin, name, append([]string{"project.read"}, tc.codes...))
			id := createUserForHTTPTest(t, f.router, admin, name, tc.department, nil)
			bindRoleAndProjectForHTTPTest(t, f.router, admin, id, role, tc.membership)
			actor := loginForDepartmentTest(t, f.router, name)
			request := func(method, path string, allow, show bool) []byte {
				t.Helper()
				res := deliveryVariableProjectRequest(t, f, actor, method, path, project, nil)
				want := http.StatusForbidden
				if allow {
					want = http.StatusOK
				}
				if res.Code != want {
					t.Fatalf("%s %s 状态 %d，预期 %d", method, path, res.Code, want)
				}
				if bytes.Contains(res.Body.Bytes(), []byte(marker)) != show {
					t.Fatalf("%s %s 密钥正文可见性不符合角色权限", method, path)
				}
				return res.Body.Bytes()
			}
			catalog := request(http.MethodGet, list, tc.read, false)
			if tc.read {
				var rows struct {
					Variables []cicd.VariableView `json:"variables"`
				}
				if json.Unmarshal(catalog, &rows) != nil || len(rows.Variables) != 4 || !bytes.Contains(catalog, []byte("mode: first")) || !bytes.Contains(catalog, []byte("mode: second")) {
					t.Fatal("当前项目两个应用和主机组的配置目录不完整")
				}
				for _, row := range rows.Variables {
					want, ok := expected[row.ID]
					if !ok || row.ProjectID != project || row.ApplicationID != want.ApplicationID || row.EnvironmentID != want.EnvironmentID || row.IsSecret != want.IsSecret || row.IsSecret && row.Value != nil {
						t.Fatal("配置归属或密钥隐藏不正确")
					}
				}
			}
			for _, revision := range revisions {
				request(http.MethodGet, revision, tc.read, false)
				request(http.MethodPost, revision+"/reveal", tc.show, tc.show)
			}
			ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: id, ProjectID: project, DepartmentID: dept})
			err := f.deps.Pipelines.CheckDeliveryPermission(ctx, id, "delivery_variable.execute")
			if tc.execute && err != nil || !tc.execute && !errors.Is(err, cicd.ErrExecutionAuthorization) {
				t.Fatalf("使用权限不符 %v", err)
			}
		})
	}
}
