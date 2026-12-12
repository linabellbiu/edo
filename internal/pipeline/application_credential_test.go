package pipeline

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/credential"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/repository"
)

type credentialScopeRefs struct {
	calls int
}

func (l *credentialScopeRefs) ListRefs(_ context.Context, _ model.GitRepository, token string) (repository.RefResult, error) {
	l.calls++
	if token == "" {
		return repository.RefResult{}, errors.New("测试仓库未收到令牌")
	}
	return repository.RefResult{Branches: []repository.GitRef{{Name: "main", SHA: strings.Repeat("a", 40)}}}, nil
}

func applicationTokenContext(userID string) context.Context {
	return database.WithDepartmentScope(context.Background(), database.DepartmentScope{
		DepartmentID: database.DefaultDepartmentID, ProjectID: database.GlobalDefaultProjectID(), UserID: userID,
	})
}

func applicationToken(t *testing.T, s *Service, owner, scope string) string {
	t.Helper()
	value := "unit-test-application-token"
	token, err := credential.NewService(s.db, s.secrets).Create(applicationTokenContext(owner), owner, credential.Input{
		Scope: scope, Name: scope + "-" + owner, Provider: model.GitProviderGeneric, AuthType: model.GitAuthToken, Secret: &value,
	})
	if err != nil {
		t.Fatal(err)
	}
	return token.ID
}

// 模拟升级前的旧引用，以及应用保存后由其他流程更换的 Git 或平台 API 令牌。
func setApplicationTokenReference(t *testing.T, db *gorm.DB, repositoryID, gitToken, apiToken string) {
	t.Helper()
	fields := map[string]any{"auth_type": model.GitAuthToken, "credential_id": gitToken, "api_credential_id": nil}
	if apiToken != "" {
		fields["api_credential_id"] = apiToken
	}
	if err := db.Model(&model.GitRepository{}).Where("uuid = ?", repositoryID).Updates(fields).Error; err != nil {
		t.Fatal(err)
	}
}

func TestApplicationCredentialScopeOnCreateAndRepositoryChange(t *testing.T) {
	s, db, _, id := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin", "operator")
	admin, operator := applicationTokenContext("admin"), applicationTokenContext("operator")
	personal := applicationToken(t, s, "admin", model.GitCredentialPersonal)
	project := applicationToken(t, s, "admin", model.GitCredentialProject)
	other, err := s.repositories.Create(admin, "admin", repository.Input{
		Name: "alternative", Provider: model.GitProviderGeneric, AuthType: model.GitAuthNone,
		CloneURL: "https://git.example.com/team/alternate.git", DefaultBranch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	setApplicationTokenReference(t, db, id, personal, "")
	target := ApplicationInput{Name: "private_source", RepositoryID: id}
	if _, err := s.CreateApplication(operator, "operator", target); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("其他账号不能使用个人令牌创建应用，实际错误 %v", err)
	}
	if _, err := s.CreateApplication(admin, "admin", target); err != nil {
		t.Fatalf("本人应能创建应用 %v", err)
	}
	target.Name = "changed_source"
	app, err := s.CreateApplication(admin, "admin", ApplicationInput{Name: target.Name, RepositoryID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateApplication(operator, app.ID, target); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("其他账号不能代替创建人绑定个人令牌 %v", err)
	}
	if got, err := s.UpdateApplication(admin, app.ID, target); err != nil || got.RepositoryID != id {
		t.Fatalf("令牌所属人应能为自己的应用换仓 %v", err)
	}
	target.Name = "shared_source"
	setApplicationTokenReference(t, db, id, project, personal)
	if _, err := s.CreateApplication(operator, "operator", target); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("Git 项目令牌不能绕过个人 API 令牌限制 %v", err)
	}
	setApplicationTokenReference(t, db, id, project, project)
	if _, err := s.CreateApplication(operator, "operator", target); err != nil {
		t.Fatalf("项目内其他创建人应可共用项目令牌 %v", err)
	}
	// 即使保存了来自其他项目的引用，也不得继续新建应用。
	if err := db.Model(&model.GitCredential{}).Where("uuid = ?", project).Update("project_id", "another-project").Error; err != nil {
		t.Fatal(err)
	}
	target.Name = "cross_project_source"
	if _, err := s.CreateApplication(admin, "admin", target); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("项目令牌创建人不能跨项目引用该令牌 %v", err)
	}
}

func TestApplicationCredentialScopePollingAndRetry(t *testing.T) {
	s, db, secrets, id := newPipelineTestService(t)
	app := createManualRunTestApplication(t, s, db, id, "private_poll")
	if err := db.Model(app.Workflow).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}
	refs := &credentialScopeRefs{}
	s.repositories = repository.NewService(db, secrets, credential.NewService(db, secrets), refs)
	private := applicationToken(t, s, "admin", model.GitCredentialPersonal)
	foreign := applicationToken(t, s, "operator", model.GitCredentialPersonal)
	setApplicationTokenReference(t, db, id, private, "")
	if _, _, err := s.SyncApplication(context.Background(), app.ID, "poll"); err != nil || refs.calls != 1 {
		t.Fatalf("无人值守轮询应使用应用创建人的凭据，调用 %d 次，错误 %v", refs.calls, err)
	}
	operator := applicationTokenContext("operator")
	if _, err := s.ListApplicationRefs(operator, app.ID); err != nil || refs.calls != 2 {
		t.Fatalf("有执行权限的触发人不改变应用身份，调用 %d 次，错误 %v", refs.calls, err)
	}
	now := time.Now().UTC()
	run := model.PipelineRun{
		ID: "failed-run", ApplicationID: app.ID, WorkflowID: app.Workflow.ID, CreatedBy: "operator",
		Status: model.PipelineRunFailed, Stage: "failed", Trigger: "manual",
		Ref: "refs/heads/main", CommitSHA: strings.Repeat("a", 40), CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	setApplicationTokenReference(t, db, id, foreign, "")
	if _, err := s.ListApplicationRefs(operator, app.ID); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("即使令牌属于当前触发人也不能替别人的应用读取 %v", err)
	}
	if _, _, err := s.SyncApplication(context.Background(), app.ID, "poll"); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("轮询不应继续使用失配的个人凭据 %v", err)
	}
	if _, err := s.RetryRun(context.Background(), run.ID, "operator"); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("重试冻结引用前应检查真实应用身份 %v", err)
	}
	var count int64
	if err := db.Model(&model.PipelineRun{}).Where("retry_of_id = ?", run.ID).Count(&count).Error; err != nil || count != 0 || refs.calls != 2 {
		t.Fatalf("越权路径不能创建重试或读取仓库，重试 %d，远端调用 %d，错误 %v", count, refs.calls, err)
	}
	project := applicationToken(t, s, "operator", model.GitCredentialProject)
	setApplicationTokenReference(t, db, id, project, "")
	if _, _, err := s.SyncApplication(context.Background(), app.ID, "poll"); err != nil || refs.calls != 3 {
		t.Fatalf("改用同项目令牌后应恢复轮询，调用 %d 次，错误 %v", refs.calls, err)
	}
}

func TestApplicationCredentialScopeBatchUsesRealProjectAndCreator(t *testing.T) {
	s, db, _, id := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin")
	personal := applicationToken(t, s, "admin", model.GitCredentialPersonal)
	project := applicationToken(t, s, "admin", model.GitCredentialProject)
	setApplicationTokenReference(t, db, id, personal, "")
	first := model.Application{
		ID: "app-a", ProjectID: database.GlobalDefaultProjectID(), CreatedBy: "admin",
		IsShared: true, AccessProjectID: "assigned-project",
	}
	second := model.Application{ID: "app-b", ProjectID: first.ProjectID, CreatedBy: "operator"}
	components := []model.PipelineRunRepository{{RepositoryID: id}}
	owners := make(runRepositoryOwners)
	owners.add(&first, components)
	if err := db.Transaction(owners.lock); err != nil {
		t.Fatalf("已分配应用仍应保留原创建人的个人令牌权限 %v", err)
	}
	owners.add(&second, components)
	owners.add(&first, components)
	if len(owners) != 1 {
		t.Fatal("同一仓库应合并锁定")
	}
	if err := db.Transaction(owners.lock); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("共享仓库不能代其他创建人的应用使用个人令牌 %v", err)
	}
	setApplicationTokenReference(t, db, id, project, "")
	if err := db.Transaction(owners.lock); err != nil {
		t.Fatalf("同项目的多个创建人应可共用项目令牌 %v", err)
	}
	second.ProjectID = first.AccessProjectID
	owners.add(&second, components)
	owners.add(&first, components)
	if err := db.Transaction(owners.lock); !errors.Is(err, credential.ErrApplicationCredentialScope) {
		t.Fatalf("分配关系不能把归属项目令牌开放给其他项目的应用 %v", err)
	}
}

func TestApplicationCredentialScopeAPIWritebackUsesApplicationNotRunCreator(t *testing.T) {
	s, db, secrets, id := newPipelineTestService(t)
	authorizeRegistryTestActors(t, s, "admin", "operator")
	ctx := context.Background()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "status_scope", RepositoryID: id})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.Header.Get("Authorization") == "" {
			t.Error("测试平台未收到带认证的状态写回")
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	for _, test := range []struct {
		owner, scope, expected string
		calls                  int32
	}{
		{"admin", model.GitCredentialPersonal, "delivered", 1},
		{"operator", model.GitCredentialPersonal, "failed", 1},
		{"operator", model.GitCredentialProject, "delivered", 2},
	} {
		value := "unit-test-application-api"
		api, err := credential.NewService(db, secrets).Create(applicationTokenContext(test.owner), test.owner, credential.Input{
			Scope: test.scope, Name: "api-" + test.scope, Provider: model.GitProviderGitea, AuthType: model.GitAuthToken, Secret: &value,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&model.GitRepository{}).Where("uuid = ?", id).Updates(map[string]any{
			"clone_url": server.URL + "/team/app.git", "provider": model.GitProviderGitea, "api_credential_id": api.ID, "allow_insecure_http": true,
		}).Error; err != nil {
			t.Fatal(err)
		}
		run := model.PipelineRun{
			ID: "writeback-" + test.scope + "-" + test.owner, ApplicationID: app.ID, WorkflowID: app.Workflows[0].ID,
			Status: model.PipelineRunSucceeded, StatusWriteback: true, CreatedBy: "operator", CommitSHA: strings.Repeat("a", 40),
		}
		if err := db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.PipelineRunRepository{ID: run.ID, PipelineRunID: run.ID, RepositoryID: id}).Error; err != nil {
			t.Fatal(err)
		}
		if err := s.ReconcileRepositoryChecks(ctx); err != nil {
			t.Fatal(err)
		}
		var item model.RepositoryCheckDelivery
		if err := db.Where("pipeline_run_id = ?", run.ID).Take(&item).Error; err != nil || item.Status != test.expected || calls.Load() != test.calls {
			t.Fatalf("平台回写范围错误 owner=%s scope=%s status=%s calls=%d err=%v", test.owner, test.scope, item.Status, calls.Load(), err)
		}
	}
}

func TestApplicationCredentialScopeDoesNotRestoreRemovedRepository(t *testing.T) {
	f := newApplicationCatalogOwnerFixture(t, true)
	ctx := projectReferenceOrdinaryOwner(t, f)
	scope, _ := database.DepartmentScopeFromContext(ctx)
	owner, _ := database.DepartmentScopeFromContext(f.owner)
	value := "unit-test-removed-source"
	token, err := credential.NewService(f.db, f.service.secrets).Create(f.owner, owner.UserID, credential.Input{
		Scope: model.GitCredentialProject, Name: "project-source", Provider: model.GitProviderGeneric, AuthType: model.GitAuthToken, Secret: &value,
	})
	if err != nil {
		t.Fatal(err)
	}
	setApplicationTokenReference(t, f.db, f.repoID, token.ID, "")
	other := model.GitRepository{
		ID: "different-source", Name: "different-source", Provider: model.GitProviderGeneric,
		CloneURL: "https://git.example.com/app/other.git", AuthType: model.GitAuthToken,
		CredentialID: &token.ID, IsActive: true,
	}
	f.put(t, &other)
	projectReferenceRemove(t, f, "repository", f.repoID)
	projectReferenceRemove(t, f, "repository", other.ID)
	ctx = database.WithProjectResourceVisibility(ctx, database.ProjectResourceVisibility{
		ProjectID: scope.ProjectID, Tables: map[string]string{"git_repositories": "repository"},
	})
	input := ApplicationInput{Name: "removed_source", RepositoryID: f.repoID, EmptyWorkflow: true}
	if app, err := f.service.CreateApplication(ctx, scope.UserID, input); app != nil || !errors.Is(err, ErrInvalidApplication) {
		t.Fatalf("共享项目令牌不能恢复已移除的仓库 %v", err)
	}
	input.RepositoryID = other.ID
	if app, err := f.service.UpdateApplication(ctx, f.app.ID, input); app != nil || !errors.Is(err, ErrApplicationProjectResourceRemoved) {
		t.Fatalf("不能把原应用切换到另一个已移除仓库 %v", err)
	}
	input.RepositoryID = f.repoID
	input.Description = "保留原仓库"
	app, err := f.service.UpdateApplication(ctx, f.app.ID, input)
	if err != nil || app.RepositoryID != f.repoID || app.Description != input.Description {
		t.Fatalf("应允许维护原有仓库绑定 %v", err)
	}
}
