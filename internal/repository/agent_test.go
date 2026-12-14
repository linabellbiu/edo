package repository

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"edo/internal/credential"
	"edo/internal/model"
)

func TestAgentSourceKeepsCredentialsLocal(t *testing.T) {
	service, _ := newRepositoryTestService(t)
	stub := &separatedCheckoutStub{}
	service.git = stub
	controlSecret := "test-control-read-credential"
	ctx := t.Context()
	saved, err := service.credentials.Create(ctx, "user-a", credential.Input{Name: "代码读取", Provider: model.GitProviderGitHub, AuthType: model.GitAuthToken, Secret: &controlSecret})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := service.Create(ctx, "user-a", Input{Name: "private", Provider: model.GitProviderGitHub, CloneURL: "https://git.example.org/team/private.git", AuthType: model.GitAuthToken, CredentialID: &saved.ID})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"config.json": `{"https://git.example.org/team/private.git":{"username":"local-user","token_file":"read-only"}}`,
		"read-only":   "test-local-read-credential\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git, err := NewAgentGit(dir)
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(ctx context.Context, project string, bindings []string) (*AgentSource, *CheckoutLease, error) {
		return service.PrepareAgentCheckout(ctx, project, repo.ID, "refs/heads/main", strings.Repeat("a", 40), "task", bindings)
	}
	identity := func(owner string) context.Context {
		return credential.WithApplication(ctx, &model.Application{ID: "app", CreatedBy: owner, ProjectID: repo.ProjectID})
	}
	if _, _, err := prepare(identity("user-b"), repo.ProjectID, git.Bindings()); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("构建机本地凭据绕过了应用归属检查 %v", err)
	}
	if _, _, err := prepare(identity("user-a"), "another-project", git.Bindings()); err == nil {
		t.Fatal("允许跨项目读取源码")
	}
	source, lease, err := prepare(identity("user-a"), repo.ProjectID, git.Bindings())
	if err != nil || lease != nil || source.CloneURL != repo.CloneURL || stub.cacheDirectory != "" {
		t.Fatalf("直连不应在控制面检出 %v", err)
	}
	username, token, err := git.credential(*source)
	if err != nil || username != "local-user" || token != "test-local-read-credential" {
		t.Fatal("未使用本机配置")
	}
	raw, err := json.Marshal([]any{source, git.Bindings()})
	if err != nil || strings.Contains(string(raw), controlSecret) || strings.Contains(string(raw), token) || strings.Contains(string(raw), username) || strings.Contains(string(raw), saved.ID) {
		t.Fatal("任务元数据或能力声明包含了凭据")
	}
	source.CloneURL += "-other"
	if _, _, err := git.credential(*source); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("凭据不能发给同站其他仓库")
	}
	source, lease, err = prepare(identity("user-a"), repo.ProjectID, nil)
	if err != nil || lease == nil || source.CloneURL != "" || stub.cacheDirectory == "" {
		t.Fatalf("没有本机凭据时应沿用原控制面检出 %v", err)
	}
	lease.Release()
}

func TestAgentBindingsRejectUnsafeDestinations(t *testing.T) {
	dir := t.TempDir()
	for _, data := range []string{
		`{"https://git.example.org/r":{"token_file":"../other"}}`,
		`{"http://git.example.org/r":{"token_file":"local"}}`,
		`{"https://user@git.example.org/r":{"token_file":"local"}}`,
		`{"ssh://git@git.example.org/r":{"token_file":"local"}}`,
		`{"https://git.example.org/r":{"ssh_key_file":"local"}}`,
		`{"https://git.example.org/r?token=x":{"token_file":"local"}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewAgentGit(dir); !errors.Is(err, ErrInvalidCredential) {
			t.Fatal("接受了无效的凭据绑定", err)
		}
	}
}

func TestAgentConcurrentCachedCheckoutsAreIsolated(t *testing.T) {
	offline := httptest.NewServer(http.NotFoundHandler())
	defer offline.Close()
	agent, err := NewAgentGit("")
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	src := AgentSource{ProjectID: "project", RepositoryID: "repo", Ref: "refs/heads/main", AuthType: model.GitAuthNone, CloneURL: offline.URL, AllowInsecureHTTP: true, Timeout: time.Second}
	objects, _, err := openCheckoutCache(src.objectCache(cache), src.CloneURL)
	if err != nil {
		t.Fatal(err)
	}
	src.CommitSHA = writeSubmoduleTestCommit(t, objects, []object.TreeEntry{{Name: "version.txt", Mode: filemode.Regular, Hash: writeSubmoduleTestBlob(t, objects, "pinned")}}).String()
	var wg sync.WaitGroup
	for range 4 {
		dir := filepath.Join(t.TempDir(), "src")
		wg.Go(func() {
			hit, err := agent.Checkout(t.Context(), src, cache, dir)
			if err != nil || !hit {
				t.Errorf("未复用固定提交 %v", err)
				return
			}
			if b, err := os.ReadFile(filepath.Join(dir, "version.txt")); err != nil || string(b) != "pinned" {
				t.Error("并发工作区内容串用", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "version.txt"), []byte("modified"), 0600); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := os.Stat(filepath.Join(src.objectCache(cache), "edo-workspaces")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("临时工作区遗留了永久版本标记")
	}
	for _, field := range []string{"project", "repository", "url", "commit"} {
		other := src
		switch field {
		case "project":
			other.ProjectID += "2"
		case "repository":
			other.RepositoryID += "2"
		case "url":
			other.CloneURL += "/new"
		case "commit":
			other.CommitSHA = strings.Repeat("b", 40)
		}
		if _, err := agent.Checkout(t.Context(), other, cache, filepath.Join(t.TempDir(), "src")); err == nil {
			t.Fatal("复用了错误缓存", field)
		}
	}
}
