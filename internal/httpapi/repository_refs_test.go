package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edo/internal/config"
	"edo/internal/model"
	"edo/internal/pipeline"
	"edo/internal/repository"
)

func TestRepositoryRejectsTokenOnSSHBeforeCredentialLookup(t *testing.T) {
	router, closeTest := newAuthTestRouter(t)
	defer closeTest()
	cookie := loginForDepartmentTest(t, router, "admin")
	input := map[string]string{
		"name": "仓库连接", "provider": "gitea", "auth_type": "token",
		"clone_url": "git@gitee.com:example/demo.git", "credential_id": "unavailable",
	}
	for _, path := range []string{"/api/v1/repositories/test", "/api/v1/repositories"} {
		res := performJSONRequest(t, router, http.MethodPost, path, input, cookie)
		var body errorResponse
		if res.Code != http.StatusBadRequest || json.Unmarshal(res.Body.Bytes(), &body) != nil ||
			body.Code != "repository_auth_mismatch" || body.Message != repository.ErrGitAuthProtocol.Error() ||
			!strings.Contains(body.Message, "HTTPS") || !strings.Contains(body.Message, "SSH 私钥") {
			t.Fatalf("%s 未明确指出 Git 地址与认证方式冲突，状态 %d，响应 %s", path, res.Code, res.Body.String())
		}
	}
}

func TestWorkflowRepositoryRefsRequireConfiguredGitCredential(t *testing.T) {
	const commit = "abcdef0123456789abcdef0123456789abcdef01"
	const token = "test-git-reader-only"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/demo.git/info/refs" || r.URL.Query().Get("service") != "git-upload-pack" {
			t.Errorf("引用查询请求意外访问了 %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		user, password, ok := r.BasicAuth()
		if !ok {
			if r.Header.Get("Authorization") != "" {
				t.Error("匿名请求不应携带其他类型凭据")
			}
			http.Error(w, "untrusted remote body", http.StatusUnauthorized)
			return
		}
		if user != "reader" || password != token {
			http.Error(w, "credential rejected", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		line := commit + " refs/heads/main\x00multi_ack\n"
		_, _ = fmt.Fprintf(w, "001e# service=git-upload-pack\n0000%04x%s0000", len(line)+4, line)
	}))
	defer upstream.Close()
	f := newReleasePlanExecutionHTTPFixture(t, commit, repository.NewGitClient(config.Git{Timeout: 3 * time.Second}))
	defer f.close()
	input := repository.Input{
		Name: "认证仓库", Provider: model.GitProviderGitee, CloneURL: upstream.URL + "/demo.git",
		DefaultBranch: "main", AuthType: model.GitAuthNone, AllowInsecureHTTP: true,
	}
	item, err := f.repositories.Create(t.Context(), "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	app, workflowID, _, _ := createReleasePlanExecutionHTTPApplication(t, f.pipelines, f.db, item.ID)
	cookie := loginForDepartmentTest(t, f.router, "admin")
	path := "/api/v1/applications/" + app.ID + "/workflows/" + workflowID + "/repository-refs"
	denied := performJSONRequest(t, f.router, http.MethodGet, path, nil, cookie)
	var body errorResponse
	if denied.Code != http.StatusBadGateway || json.Unmarshal(denied.Body.Bytes(), &body) != nil ||
		body.Code != "repository_unreachable" || !strings.Contains(body.Message, "匿名") ||
		strings.Contains(denied.Body.String(), "untrusted remote body") || strings.Contains(denied.Body.String(), upstream.URL) {
		t.Fatalf("未提供安全的匿名访问失败提示，状态 %d，响应 %s", denied.Code, denied.Body.String())
	}
	test := performJSONRequest(t, f.router, http.MethodPost, "/api/v1/repositories/"+item.ID+"/test", nil, cookie)
	if test.Code != denied.Code || !strings.Contains(test.Body.String(), body.Message) {
		t.Fatalf("连接测试与流水线引用查询应提供一致的认证提示，状态 %d", test.Code)
	}
	artifact := createReleasePlanExecutionHTTPArtifact(t, f.db, app, workflowID, commit, "")
	options := performJSONRequest(t, f.router, http.MethodGet, path, nil, cookie)
	var fallback pipeline.ManualRunOptions
	if options.Code != http.StatusOK || json.Unmarshal(options.Body.Bytes(), &fallback) != nil ||
		len(fallback.Artifacts) != 1 || fallback.Artifacts[0].ID != artifact.ID || !strings.Contains(fallback.ReferenceError, body.Message) {
		t.Errorf("已有制品应仍可用并保留认证失败提示，状态 %d", options.Code)
	}

	secret := token
	input.AuthType, input.Username, input.Credential = model.GitAuthToken, "reader", &secret
	if _, err := f.repositories.Update(t.Context(), "admin", item.ID, input); err != nil {
		t.Fatal(err)
	}
	ok := performJSONRequest(t, f.router, http.MethodGet, path, nil, cookie)
	var result pipeline.ManualRunOptions
	if ok.Code != http.StatusOK || json.Unmarshal(ok.Body.Bytes(), &result) != nil || len(result.Branches) != 1 ||
		result.Branches[0].SHA != commit || result.ReferenceError != "" || strings.Contains(ok.Body.String(), token) {
		t.Fatalf("保存 Git 凭据后应可在原会话查询分支，状态 %d", ok.Code)
	}
}
