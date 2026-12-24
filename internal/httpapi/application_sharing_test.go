package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/applicationassignment"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/pipeline"
	"edo/internal/repository"
)

const sharingCommit = "0123456789abcdef0123456789abcdef01234567"

type sharingGit struct{}

func (sharingGit) ListRefs(context.Context, model.GitRepository, string) (repository.RefResult, error) {
	return repository.RefResult{Branches: []repository.GitRef{{Name: "main", SHA: sharingCommit}}}, nil
}

func (sharingGit) Checkout(context.Context, model.GitRepository, string, string, string, string) error {
	return errors.New("接口用例仅使用固定版本目录并投递构建")
}

func newApplicationSharingFixture(t *testing.T) (*streamBoundaryFixture, *http.Cookie, string) {
	t.Helper()
	f := &streamBoundaryFixture{}
	router, cleanup := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		repos := repository.NewService(db, nil, nil, sharingGit{})
		pipelines := pipeline.NewService(db, repos, nil)
		pipelines.ConfigureExecution(nil, deps.Deployments, deps.Logger)
		pipelines.ConfigureWorkflowRuntimeManager(authTestWorkflowRuntimeManager{})
		pipelines.ConfigureDeliveryAccess(deps.Access)
		pipelines.ConfigureRealtime(deps.Realtime)
		deps.Pipelines = pipelines
		f.deps, f.db = *deps, db
	})
	t.Cleanup(cleanup)
	f.router = router
	ctx := context.Background()
	var err error
	if f.admin, err = f.deps.Accounts.FindByUsername(ctx, "admin"); err != nil {
		t.Fatal(err)
	}
	adminCookie := loginForDepartmentTest(t, router, f.admin.Username)
	if f.user, err = f.deps.Accounts.CreateUser(ctx, "shared-application-operator", "应用协作成员", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	if f.project, err = f.deps.Access.CreateProject(ctx, f.admin, "应用协作目标", "", f.user.DepartmentID); err != nil {
		t.Fatal(err)
	}
	role := createRoleForHTTPTest(t, router, adminCookie, "shared-application-target-role", []string{
		"application.read", "application.delete", access.PermissionApplicationAssign, "workflow.read",
		"pipeline_run.read", "pipeline_run.execute", access.PermissionRepositoryRead,
	})
	if err := grantProjectRole(ctx, f.deps.Access, f.admin, f.project.ID, f.user.ID, role); err != nil {
		t.Fatal(err)
	}
	f.cookie = loginForDepartmentTest(t, router, f.user.Username)
	return f, adminCookie, database.DefaultProjectID(f.admin.DepartmentID)
}

// 来源项目为默认项目，独立成员用于核对分配前后的原项目操作和持续授权。
func newSourceApplicationMember(t *testing.T, f *streamBoundaryFixture, admin *http.Cookie, role string) (string, *http.Cookie) {
	t.Helper()
	const username = "source-application-operator"
	id := createUserForHTTPTest(t, f.router, admin, username, f.admin.DepartmentID, []string{role})
	return id, loginForDepartmentTest(t, f.router, username)
}

func TestAssignedApplicationHTTPKeepsRunsAndLogsInSourceProject(t *testing.T) {
	f, admin, ownerProject := newApplicationSharingFixture(t)
	ownerContext := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
		UserID: f.admin.ID, ProjectID: ownerProject, DepartmentID: f.admin.DepartmentID,
	})
	if _, err := f.deps.Access.ResolveProject(context.Background(), f.user, ownerProject); !errors.Is(err, access.ErrProjectNotFound) {
		t.Fatalf("测试成员不能直接进入应用原项目: %v", err)
	}
	ownerRepo := createRepositoryForDepartmentTest(t, f.router, admin, "sharing-owner-repository")
	hiddenRepo := createRepositoryForDepartmentTest(t, f.router, admin, "sharing-hidden-repository")
	appID := createApplicationForDepartmentTest(t, f.router, admin, "sharing_application", ownerRepo)
	hiddenApp := createApplicationForDepartmentTest(t, f.router, admin, "sharing_hidden", hiddenRepo)
	ownerWorkflow, err := f.deps.Pipelines.GetWorkflow(ownerContext, appID)
	if err != nil {
		t.Fatal(err)
	}
	buildPlan, err := f.deps.Pipelines.CreateBuildPlan(ownerContext, f.admin.ID, pipeline.BuildPlanInput{
		Name: "应用原项目的构建方案", Kind: model.BuildPlanScript, Script: "printf result > result.txt",
		ArtifactPath: "result.txt", WorkingDirectory: ".", RuntimeImage: model.DefaultRuntimeImage, TimeoutSeconds: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	trigger := model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger, Name: "源码", Config: model.WorkflowNodeConfig{Branch: "main", Events: []string{"manual"}}}
	build := model.WorkflowNode{ID: "build", Type: model.WorkflowNodeBuild, Name: "构建", Config: model.WorkflowNodeConfig{BuildPlanID: buildPlan.ID}}
	saved, err := f.deps.Pipelines.SaveApplicationWorkflow(ownerContext, appID, ownerWorkflow.Workflow.ID, f.admin.ID, pipeline.WorkflowInput{
		SchemaVersion: model.WorkflowSchemaVersion, Name: ownerWorkflow.Workflow.Name, Revision: ownerWorkflow.Workflow.Revision,
		Activate: true, Source: trigger, Stages: []model.WorkflowStage{{ID: "build-stage", Name: "构建", Tasks: []model.WorkflowNode{build}}},
	})
	if err != nil || !saved.Valid {
		t.Fatalf("配置应用构建失败: %v", err)
	}
	request := func(method, path string, payload any) *httptest.ResponseRecorder {
		return deliveryVariableProjectRequest(t, f, f.cookie, method, path, f.project.ID, payload)
	}
	owner := func(method, path string, payload any) *httptest.ResponseRecorder {
		return deliveryVariableProjectRequest(t, f, admin, method, path, ownerProject, payload)
	}
	assignmentPath := "/applications/" + appID + "/project-assignments"
	assertStatus := func(response *httptest.ResponseRecorder, expected int) {
		t.Helper()
		if response.Code != expected {
			t.Fatalf("状态码错误: got=%d want=%d body=%s", response.Code, expected, response.Body.String())
		}
	}
	decodeSnapshot := func(response *httptest.ResponseRecorder) applicationassignment.Snapshot {
		t.Helper()
		assertStatus(response, http.StatusOK)
		var snapshot applicationassignment.Snapshot
		if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil || snapshot.Revision == "" {
			t.Fatalf("分配快照无效: %v", err)
		}
		return snapshot
	}
	before := request(http.MethodGet, "/applications", nil)
	assertStatus(before, http.StatusOK)
	if strings.Contains(before.Body.String(), appID) {
		t.Fatal("未分配时其他项目能看到应用")
	}
	initial := decodeSnapshot(owner(http.MethodGet, assignmentPath, nil))
	assigned := decodeSnapshot(owner(http.MethodPut, assignmentPath, map[string]any{"project_ids": []string{f.project.ID}, "revision": initial.Revision}))

	response := request(http.MethodGet, "/applications", nil)
	assertStatus(response, http.StatusOK)
	var listed struct{ Applications []model.Application }
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || len(listed.Applications) != 1 {
		t.Fatalf("目标只能读取已分配应用: body=%s err=%v", response.Body.String(), err)
	}
	visible := listed.Applications[0]
	if visible.ID != appID || visible.ProjectID != ownerProject || !visible.IsShared || visible.AccessProjectID != f.project.ID ||
		visible.Repository.ID != "" || visible.RepositoryID != "" || len(visible.Workflows) != 0 ||
		strings.Contains(response.Body.String(), ownerRepo) || strings.Contains(response.Body.String(), buildPlan.ID) {
		t.Fatalf("分配应用列表丢失范围或泄漏来源资源: %+v", visible)
	}
	response = request(http.MethodGet, "/repositories", nil)
	assertStatus(response, http.StatusOK)
	if strings.Contains(response.Body.String(), ownerRepo) || strings.Contains(response.Body.String(), hiddenRepo) {
		t.Fatalf("应用分配泄漏原项目仓库通用目录: %s", response.Body.String())
	}
	assertStatus(request(http.MethodGet, "/applications/"+hiddenApp+"/workflows", nil), http.StatusNotFound)
	workflowPath := "/applications/" + appID + "/workflows/" + saved.Workflow.ID
	assertStatus(request(http.MethodGet, workflowPath, nil), http.StatusNotFound)
	assertStatus(request(http.MethodPost, workflowPath+"/pipeline-runs", nil), http.StatusNotFound)
	assertStatus(request(http.MethodDelete, "/applications/"+appID, nil), http.StatusNotFound)
	assertStatus(owner(http.MethodGet, workflowPath, nil), http.StatusOK)
	assertStatus(request(http.MethodPut, assignmentPath, map[string]any{"revision": assigned.Revision, "project_ids": []string{}}), http.StatusNotFound)

	decodeRun := func(response *httptest.ResponseRecorder, status int) model.PipelineRun {
		t.Helper()
		assertStatus(response, status)
		var body struct {
			Run model.PipelineRun `json:"pipeline_run"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Run.ID == "" {
			t.Fatalf("运行响应无效: %v", err)
		}
		return body.Run
	}
	pending := decodeRun(owner(http.MethodPost, workflowPath+"/pipeline-runs", nil), http.StatusCreated)
	runPath := "/pipeline-runs/" + pending.ID
	assertStatus(request(http.MethodPost, runPath+"/execute", nil), http.StatusNotFound)
	running := decodeRun(owner(http.MethodPost, runPath+"/execute", map[string]any{"ref": "refs/heads/main", "commit_sha": sharingCommit, "source_node_id": trigger.ID}), http.StatusOK)
	var stored model.PipelineRun
	if err := f.db.First(&stored, "uuid = ?", running.ID).Error; err != nil || running.Status != model.PipelineRunRunning || stored.ProjectID != ownerProject ||
		stored.DepartmentID != f.admin.DepartmentID || stored.AccessProjectID != "" || stored.ApplicationProjectAssignmentID != "" || stored.CreatedBy != f.admin.ID {
		t.Fatalf("来源项目发起运行时错误借用了其他项目分配: status=%s err=%v", running.Status, err)
	}
	assertStatus(request(http.MethodGet, runPath, nil), http.StatusNotFound)
	assertStatus(owner(http.MethodGet, runPath, nil), http.StatusOK)
	for _, path := range []string{"/pipeline-runs", "/pipeline-runs/latest-by-workflow"} {
		response = request(http.MethodGet, path, nil)
		assertStatus(response, http.StatusOK)
		if strings.Contains(response.Body.String(), running.ID) || strings.Contains(response.Body.String(), saved.Workflow.ID) {
			t.Fatalf("分配应用暴露来源项目的运行记录: %s", path)
		}
	}
	response = owner(http.MethodGet, "/pipeline-runs", nil)
	assertStatus(response, http.StatusOK)
	var history pipeline.RunQueryResult
	if err := json.Unmarshal(response.Body.Bytes(), &history); err != nil || history.Total != 1 || len(history.Runs) != 1 || history.Runs[0].ID != running.ID {
		t.Fatalf("来源项目运行列表遗漏本项目运行: %s err=%v", response.Body.String(), err)
	}
	var audits []model.AuditLog
	if err := f.db.Where("resource_id = ? AND actor_user_id = ? AND result = ? AND action IN ?", running.ID, f.admin.ID, model.AuditSucceeded,
		[]string{"pipeline.prepare", "workflow_run.execute"}).Find(&audits).Error; err != nil || len(audits) != 2 {
		t.Fatalf("发起运行没有记录真实操作者: count=%d err=%v", len(audits), err)
	}
	for _, entry := range audits {
		var metadata map[string]any
		if err := json.Unmarshal(entry.Metadata, &metadata); err != nil || entry.ProjectID != ownerProject ||
			metadata["owner_project_id"] != ownerProject || metadata["access_project_id"] != ownerProject || metadata["application_id"] != appID {
			t.Fatalf("运行审计遗漏实际访问项目和应用原项目: %+v err=%v", entry, err)
		}
	}
	const firstLine = "原项目的构建终端日志"
	if err := f.db.Create(&model.PipelineRunLog{PipelineRunID: running.ID, Stage: "build", Message: firstLine}).Error; err != nil {
		t.Fatal(err)
	}
	assertStatus(request(http.MethodGet, runPath+"/logs", nil), http.StatusNotFound)
	response = owner(http.MethodGet, runPath+"/logs", nil)
	assertStatus(response, http.StatusOK)
	if !strings.Contains(response.Body.String(), firstLine) {
		t.Fatalf("授权项目未读取原项目日志: %s", response.Body.String())
	}
	server := httptest.NewServer(f.router)
	t.Cleanup(server.Close)
	dialer := websocket.Dialer{Subprotocols: []string{pipelineLogSubprotocol}, HandshakeTimeout: 3 * time.Second}
	headers := make(http.Header)
	headers.Set("Cookie", f.cookie.String())
	headers.Set("X-EDO-Project-ID", f.project.ID)
	logURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1" + runPath + "/logs/ws"
	denied, handshake, err := dialer.Dial(logURL, headers)
	if denied != nil {
		_ = denied.Close()
		t.Fatal("被分配项目不应打开来源项目日志连接")
	}
	if err == nil || handshake == nil || handshake.StatusCode != http.StatusNotFound {
		t.Fatalf("跨项目日志握手未被拒绝: %v", err)
	}
	_ = handshake.Body.Close()
	readerRole := createRoleForHTTPTest(t, f.router, admin, "source-log-reader", []string{"pipeline_run.read", "application.read"})
	readerID, reader := newSourceApplicationMember(t, f, admin, readerRole)
	headers.Set("Cookie", reader.String())
	headers.Set("X-EDO-Project-ID", ownerProject)
	connection, handshake, err := dialer.Dial(logURL, headers)
	if err != nil {
		if handshake != nil {
			_ = handshake.Body.Close()
			t.Fatalf("来源项目日志握手失败: %d %v", handshake.StatusCode, err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var event pipelineLogEvent
	if err := connection.ReadJSON(&event); err != nil || event.Type != "logs" || len(event.Logs) == 0 {
		t.Fatalf("真实日志连接没有收到授权日志: %v", err)
	}

	decodeSnapshot(owner(http.MethodPut, assignmentPath, map[string]any{"project_ids": []string{}, "revision": assigned.Revision}))
	if err := f.deps.Access.SetUserRoles(t.Context(), readerID, nil); err != nil {
		t.Fatal(err)
	}
	f.deps.Realtime.LogsChanged(ownerContext, running.ID)
	if err := connection.ReadJSON(&event); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatalf("已撤销的长连接仍能接收日志: %v", err)
	}
	for _, path := range []string{workflowPath, runPath, runPath + "/logs"} {
		assertStatus(request(http.MethodGet, path, nil), http.StatusNotFound)
	}
	for _, path := range []string{"/applications", "/pipeline-runs"} {
		response = request(http.MethodGet, path, nil)
		assertStatus(response, http.StatusOK)
		if strings.Contains(response.Body.String(), appID) || strings.Contains(response.Body.String(), running.ID) {
			t.Fatalf("撤销后列表仍暴露已分配应用或运行: %s", response.Body.String())
		}
	}
	if err := f.db.Model(&stored).Update("status", model.PipelineRunSucceeded).Error; err != nil {
		t.Fatal(err)
	}
	assertStatus(owner(http.MethodDelete, "/applications/"+appID, nil), http.StatusNoContent)
	assertStatus(owner(http.MethodGet, runPath, nil), http.StatusOK)
	assertStatus(owner(http.MethodGet, runPath+"/logs", nil), http.StatusOK)
}
