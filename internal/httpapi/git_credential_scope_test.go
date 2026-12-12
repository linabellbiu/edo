package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"edo/internal/access"
	"edo/internal/model"
)

func TestGitCredentialHTTPProjectMembersAndApplications(t *testing.T) {
	f := newStreamBoundaryFixture(t)
	ctx := context.Background()
	other, err := f.deps.Access.CreateProject(ctx, f.admin, "测试另一令牌项目", "", f.user.DepartmentID)
	if err != nil {
		t.Fatal(err)
	}
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	project := f.project.ID
	role, err := f.deps.Access.CreateRole(ctx, access.RoleInput{
		Name: "credential-usage", DisplayName: "令牌引用测试",
		Permissions: []string{"credential.read", "credential.create", "repository.read", "repository.create", "repository.update", "repository.execute", "application.create", "application.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.setRoles(t, role.ID)
	member := loginForDepartmentTest(t, f.router, f.user.Username)
	call := func(actor *http.Cookie, projectID, method, path string, payload any, status int) *httptest.ResponseRecorder {
		t.Helper()
		response := deliveryVariableProjectRequest(t, f, actor, method, path, projectID, payload)
		if response.Code != status {
			t.Fatalf("%s %s 状态 %d，预期 %d", method, path, response.Code, status)
		}
		return response
	}
	const synthetic = "test-scope-value-only"
	create := func(actor *http.Cookie, scope, name string) string {
		t.Helper()
		body := map[string]any{"scope": scope, "name": name, "provider": "github", "auth_type": "token", "secret": synthetic, "project_id": other.ID}
		response := call(actor, project, "POST", "/git-credentials", body, 201)
		var data struct{ Credential credentialResponse }
		if json.Unmarshal(response.Body.Bytes(), &data) != nil || data.Credential.ID == "" || data.Credential.Scope != scope ||
			scope == "project" && data.Credential.ProjectID != project || scope == "personal" && data.Credential.ProjectID != "" || bytes.Contains(response.Body.Bytes(), []byte(synthetic)) {
			t.Fatal("创建响应归属不正确或包含密钥")
		}
		return data.Credential.ID
	}
	personal := create(admin, "personal", "同名令牌")
	shared := create(admin, "project", "同名令牌")
	memberPrivate := create(member, "personal", "同名令牌")
	for _, check := range []struct {
		actor   *http.Cookie
		project string
		want    []string
	}{
		{admin, project, []string{personal, shared}}, {member, project, []string{memberPrivate, shared}},
		{admin, other.ID, []string{personal}},
	} {
		out := call(check.actor, check.project, "GET", "/git-credentials", nil, 200)
		var data struct{ Credentials []credentialResponse }
		if json.Unmarshal(out.Body.Bytes(), &data) != nil || len(data.Credentials) != len(check.want) || bytes.Contains(out.Body.Bytes(), []byte(synthetic)) {
			t.Fatal("令牌列表范围或脱敏错误")
		}
		for _, id := range check.want {
			if !bytes.Contains(out.Body.Bytes(), []byte(id)) {
				t.Fatal("未列出有权使用的令牌")
			}
		}
	}
	call(member, other.ID, "GET", "/git-credentials", nil, 403)
	call(member, project, "GET", "/git-credentials/"+shared+"/secret", nil, 403)
	call(admin, project, "GET", "/git-credentials/"+memberPrivate+"/secret", nil, 404)
	call(admin, other.ID, "GET", "/git-credentials/"+shared+"/secret", nil, 404)
	call(admin, project, "PUT", "/git-credentials/"+shared, map[string]any{"scope": "personal", "name": "禁止改范围", "provider": "github", "auth_type": "token"}, 400)
	call(member, project, "DELETE", "/git-credentials/"+shared, nil, 403)
	repo := func(name, id string) map[string]any {
		return map[string]any{"name": name, "provider": "github", "clone_url": "https://github.com/example/" + name + ".git", "auth_type": "token", "credential_id": id, "api_credential_id": id}
	}
	addApp := func(actor *http.Cookie, name, repoID string, status int) {
		t.Helper()
		call(actor, project, "POST", "/applications", map[string]any{"name": name, "repository_id": repoID, "poll_interval_seconds": 60}, status)
	}
	call(member, project, "POST", "/repositories", repo("no_foreign", personal), 400)
	call(admin, other.ID, "POST", "/repositories", repo("no_cross", shared), 400)
	sharedRepo := operationsID(t, call(member, project, "POST", "/repositories", repo("team", shared), 201), "repository")
	privateRepo := operationsID(t, call(admin, project, "POST", "/repositories", repo("owner", personal), 201), "repository")
	list := call(member, project, "GET", "/repositories", nil, 200)
	if !bytes.Contains(list.Body.Bytes(), []byte(shared)) || bytes.Contains(list.Body.Bytes(), []byte(personal)) {
		t.Fatal("仓库返回了不属于当前用户的个人令牌引用，或缺少项目令牌")
	}
	addApp(member, "team_user", sharedRepo, 201)
	addApp(admin, "team_admin", sharedRepo, 201)
	addApp(admin, "owner_admin", privateRepo, 201)
	addApp(member, "owner_user", privateRepo, 403)
	call(member, project, "POST", "/repositories/"+privateRepo+"/test", nil, 403)
	apps := call(member, project, "GET", "/applications", nil, 200)
	if bytes.Contains(apps.Body.Bytes(), []byte(personal)) {
		t.Fatal("应用列表泄露了其他成员的令牌引用")
	}
	call(member, project, "PUT", "/repositories/"+sharedRepo, repo("team", memberPrivate), 403)
	call(admin, project, "DELETE", "/git-credentials/"+shared, nil, 409)
	if err := f.deps.Access.RemoveProjectMember(ctx, f.admin, project, f.user.ID); err != nil {
		t.Fatal(err)
	}
	call(member, project, "GET", "/git-credentials", nil, 403)
}

func TestGitCredentialProjectSurvivesCreatorRemoval(t *testing.T) {
	f := newStreamBoundaryFixture(t)
	ctx := context.Background()
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	role, err := f.deps.Access.CreateRole(ctx, access.RoleInput{Name: "credential-maker", DisplayName: "项目令牌创建者", Permissions: []string{"credential.create"}})
	if err != nil {
		t.Fatal(err)
	}
	f.setRoles(t, role.ID)
	member := loginForDepartmentTest(t, f.router, f.user.Username)
	created := deliveryVariableProjectRequest(t, f, member, "POST", "/git-credentials", f.project.ID, map[string]any{
		"scope": "project", "name": "团队令牌", "provider": "github", "auth_type": "token", "secret": "test-shared-value",
	})
	if created.Code != 201 {
		t.Fatalf("项目令牌创建失败，状态 %d", created.Code)
	}
	id := operationsID(t, created, "credential")
	if err := f.deps.Access.DeleteProject(ctx, f.admin, f.project.ID); !errors.Is(err, access.ErrProjectInUse) {
		t.Fatalf("仍有项目令牌时误删项目: %v", err)
	}
	if err := f.deps.Access.DeleteUser(ctx, f.user.ID); err != nil {
		t.Fatal(err)
	}
	var saved model.GitCredential
	if err := f.db.Where("uuid = ? AND project_id = ?", id, f.project.ID).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	revealed := deliveryVariableProjectRequest(t, f, admin, "GET", "/git-credentials/"+id+"/secret", f.project.ID, nil)
	if revealed.Code != 200 || revealed.Header().Get("Cache-Control") != "no-store" || !bytes.Contains(revealed.Body.Bytes(), []byte("test-shared-value")) {
		t.Fatalf("项目令牌未独立保留，状态 %d", revealed.Code)
	}
	deleted := deliveryVariableProjectRequest(t, f, admin, "DELETE", "/git-credentials/"+id, f.project.ID, nil)
	if deleted.Code != 204 {
		t.Fatalf("项目令牌无法管理，状态 %d", deleted.Code)
	}
}
