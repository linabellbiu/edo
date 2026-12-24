package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"gorm.io/gorm"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/pipeline"
	"edo/internal/repository"
)

// TestDeliveryPermissionMatrixHTTP 使用八位普通成员的独立会话验证三个部门和五个项目。
// 所有授权变更均经 HTTP 接口，固定 Git 版本以便在隔离数据库中验证真实运行入队。
func TestDeliveryPermissionMatrixHTTP(t *testing.T) {
	f := &streamBoundaryFixture{}
	router, closeTest := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		repos := repository.NewService(db, nil, deps.Credentials, sharingGit{})
		deps.Pipelines = pipeline.NewService(db, repos, nil)
		deps.Pipelines.ConfigureExecution(nil, deps.Deployments, deps.Logger)
		deps.Pipelines.ConfigureWorkflowRuntimeManager(authTestWorkflowRuntimeManager{})
		deps.Pipelines.ConfigureDeliveryAccess(deps.Access)
		deps.Pipelines.ConfigureRealtime(deps.Realtime)
		f.db = db
	})
	defer closeTest()
	f.router = router
	admin := loginForDepartmentTest(t, router, "admin")
	const fakeValue = "matrix-test-value-only"
	call := func(actor *http.Cookie, project, method, path string, input any, status int) *httptest.ResponseRecorder {
		t.Helper()
		response := deliveryVariableProjectRequest(t, f, actor, method, path, project, input)
		assertOperationsRedacted(t, response, fakeValue)
		if response.Code != status {
			var result errorResponse
			_ = json.Unmarshal(response.Body.Bytes(), &result)
			t.Fatalf("%s %s 项目 %s 状态 %d，预期 %d，错误码 %s，提示 %s", method, path, project, response.Code, status, result.Code, result.Message)
		}
		return response
	}
	development := createDepartmentForHTTPTest(t, router, admin, "交付矩阵研发部")
	operations := createDepartmentForHTTPTest(t, router, admin, "交付矩阵运维部")
	external := createDepartmentForHTTPTest(t, router, admin, "交付矩阵协作部")
	origin := createOrdinaryProjectForHTTPTest(t, router, admin, "应用归属", development)
	review := createOrdinaryProjectForHTTPTest(t, router, admin, "应用审阅", development)
	release := createOrdinaryProjectForHTTPTest(t, router, admin, "应用发布", operations)
	control := createOrdinaryProjectForHTTPTest(t, router, admin, "部门内隔离", operations)
	isolated := createOrdinaryProjectForHTTPTest(t, router, admin, "外部隔离", external)

	basic := createRoleForHTTPTest(t, router, admin, "matrix-basic", []string{"project.read", "credential.read", "credential.create"})
	read := createRoleForHTTPTest(t, router, admin, "matrix-read", []string{"application.read", "repository.read", "workflow.read", "pipeline_run.read"})
	edit := createRoleForHTTPTest(t, router, admin, "matrix-edit", []string{"application.create", "application.update", "repository.create", "workflow.create", "workflow.update"})
	run := createRoleForHTTPTest(t, router, admin, "matrix-run", []string{"application.update", "pipeline_run.execute"})
	type member struct {
		id       string
		cookie   *http.Cookie
		projects map[string][]string
	}
	members := map[string]member{}
	newMember := func(name, department string, projects map[string][]string) member {
		t.Helper()
		id := createUserForHTTPTest(t, router, admin, name, department, []string{basic})
		for project := range projects {
			call(admin, "", "PUT", "/projects/"+project+"/members/"+id, nil, 204)
		}
		m := member{id, loginForDepartmentTest(t, router, name), projects}
		members[id] = m
		return m
	}
	developer := newMember("matrix-developer", development, map[string][]string{origin: {read, edit}})
	peer := newMember("matrix-peer", development, map[string][]string{origin: {read, edit}, review: {read}})
	newMember("matrix-reviewer", development, map[string][]string{review: {read}})
	publisher := newMember("matrix-publisher", operations, map[string][]string{release: {read, run}, review: {read}})
	viewer := newMember("matrix-viewer", operations, map[string][]string{release: {read}})
	other := newMember("matrix-other", operations, map[string][]string{control: {read, run}})
	guest := newMember("matrix-guest", external, map[string][]string{release: {read, run}, isolated: {read}})
	newMember("matrix-isolated", external, map[string][]string{isolated: {read}})
	projects := []string{origin, review, release, control, isolated}
	saveRoles := func(project string) {
		t.Helper()
		path := "/projects/" + project + "/authorization"
		var preview access.ProjectAuthorizationView
		if err := json.Unmarshal(call(admin, "", "GET", path, nil, 200).Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		for i := range preview.Members {
			item := &preview.Members[i]
			item.RoleIDs = members[item.UserID].projects[project]
		}
		input := access.ProjectAuthorizationInput{Revision: preview.Revision, Members: preview.Members}
		call(admin, "", "PUT", path, input, 200)
	}
	for _, project := range projects {
		saveRoles(project)
	}

	// 同名个人令牌随本人跨项目可见，项目令牌仅随项目成员资格可用。
	createToken := func(scope string) string {
		t.Helper()
		input := map[string]any{"scope": scope, "name": "交付验收", "provider": "gitee", "auth_type": "token", "secret": fakeValue}
		return operationsID(t, call(peer.cookie, origin, "POST", "/git-credentials", input, 201), "credential")
	}
	personal, shared := createToken("personal"), createToken("project")
	for _, item := range []struct {
		actor   member
		project string
		want    []string
	}{
		{peer, origin, []string{personal, shared}},
		{peer, review, []string{personal}},
		{developer, origin, []string{shared}},
		{publisher, release, nil},
	} {
		var result struct{ Credentials []credentialResponse }
		if err := json.Unmarshal(call(item.actor.cookie, item.project, "GET", "/git-credentials", nil, 200).Body.Bytes(), &result); err != nil || len(result.Credentials) != len(item.want) {
			t.Fatalf("令牌可见数量错误，成员 %s 项目 %s，错误 %v", item.actor.id, item.project, err)
		}
		for _, id := range item.want {
			if !slices.ContainsFunc(result.Credentials, func(token credentialResponse) bool { return token.ID == id }) {
				t.Fatal("令牌未按成员或项目范围展示")
			}
		}
	}
	newRepo := func(actor member, name, credential string, status int) string {
		t.Helper()
		input := map[string]any{"name": name, "provider": "gitee", "clone_url": "https://gitee.com/example/" + name + ".git", "auth_type": "token", "credential_id": credential}
		response := call(actor.cookie, origin, "POST", "/repositories", input, status)
		if status == 201 {
			return operationsID(t, response, "repository")
		}
		return ""
	}
	newRepo(developer, "foreign", personal, 400)
	teamRepo := newRepo(developer, "team", shared, 201)
	privateRepo := newRepo(peer, "personal", personal, 201)
	createApp := func(actor member, name, repo string, status int) string {
		t.Helper()
		input := map[string]any{"name": name, "repository_id": repo, "poll_interval_seconds": 60}
		response := call(actor.cookie, origin, "POST", "/applications", input, status)
		if status == 201 {
			return operationsID(t, response, "application")
		}
		return ""
	}
	createApp(developer, "foreign_app", privateRepo, 403)
	privateApp := createApp(peer, "private_app", privateRepo, 201)
	app := createApp(developer, "shared_app", teamRepo, 201)

	path := "/applications/" + app
	workflows := path + "/workflows"
	var created struct{ Workflow model.ReleaseWorkflow }
	if err := json.Unmarshal(call(developer.cookie, origin, "POST", workflows, workflowCreateRequest{Name: "人工发布"}, 201).Body.Bytes(), &created); err != nil || created.Workflow.ID == "" {
		t.Fatalf("创建流水线失败 %v", err)
	}
	workflow := workflows + "/" + created.Workflow.ID
	input := workflowRequest{
		SchemaVersion: model.WorkflowSchemaVersion, Name: created.Workflow.Name, Revision: created.Workflow.Revision, Activate: true,
		Source: model.WorkflowNode{ID: "source", Type: model.WorkflowNodeTrigger, Name: "源码", Config: model.WorkflowNodeConfig{Branch: "main", Events: []string{"manual"}}},
		Stages: []model.WorkflowStage{{ID: "check", Name: "检查", Tasks: []model.WorkflowNode{
			{ID: "test", Type: model.WorkflowNodeShell, Name: "验证", Config: model.WorkflowNodeConfig{Script: "echo ok"}},
		}}},
	}
	call(developer.cookie, origin, "PUT", workflow, input, 200)
	f.cookie = admin
	before := applicationAssignmentHTTPGet(t, f, origin, app)
	assign := func(targets ...string) {
		t.Helper()
		response := call(admin, origin, "PUT", path+"/project-assignments", map[string]any{"revision": before.Revision, "project_ids": targets}, 200)
		if err := json.Unmarshal(response.Body.Bytes(), &before); err != nil || len(before.AssignedProjectIDs) != len(targets) {
			t.Fatalf("应用分配结果不一致 %v", err)
		}
	}
	assign(release, review)
	// 同一部门与跨部门都逐项目验证，明确区分无权进入、有权进入但无应用、已分配、来源项目。
	for _, m := range members {
		for _, project := range projects {
			if _, ok := m.projects[project]; !ok {
				call(m.cookie, project, "GET", "/applications", nil, 403)
				continue
			}
			response := call(m.cookie, project, "GET", "/applications", nil, 200)
			var list struct{ Applications []model.Application }
			if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
				t.Fatal(err)
			}
			switch project {
			case origin:
				if len(list.Applications) != 2 || !slices.ContainsFunc(list.Applications, func(a model.Application) bool { return a.ID == privateApp }) ||
					!slices.ContainsFunc(list.Applications, func(a model.Application) bool { return a.ID == app && !a.IsShared }) {
					t.Fatal("归属项目缺少自有应用")
				}
			case release, review:
				if len(list.Applications) != 1 {
					t.Fatalf("项目 %s 已分配应用数错误", project)
				}
				a := list.Applications[0]
				if a.ID != app || !a.IsShared || a.AccessProjectID != project || a.ProjectID != origin || a.Repository.ID != "" || a.RepositoryID != "" || len(a.Workflows) != 0 {
					t.Fatal("分配应用的项目标识错误或带出了来源项目的仓库、流水线")
				}
				call(m.cookie, project, "GET", "/applications/"+privateApp+"/workflows", nil, 404)
				call(m.cookie, project, "GET", workflows, nil, 404)
				call(m.cookie, project, "GET", workflow, nil, 404)
			default:
				if len(list.Applications) != 0 {
					t.Fatal("对照项目出现未分配的应用")
				}
			}
		}
		call(m.cookie, database.GlobalDefaultProjectID(), "GET", "/applications", nil, 403)
	}
	// 分配应用只展示基本信息，目标项目有编辑和执行权限也不能操作来源项目资源。
	update := applicationRequest{Name: "shared_app", Description: "发布员复核", RepositoryID: teamRepo, PollIntervalSeconds: 60}
	call(viewer.cookie, release, "PUT", path, update, 403)
	call(publisher.cookie, review, "PUT", path, update, 403)
	call(publisher.cookie, release, "PUT", path, update, 404)
	update.RepositoryID = privateRepo
	call(publisher.cookie, release, "PUT", path, update, 404)
	var saved model.Application
	if err := f.db.Where("uuid = ?", app).Take(&saved).Error; err != nil || saved.Description != "" || saved.RepositoryID != teamRepo {
		t.Fatalf("跨项目修改了应用说明或仓库关联 %v", err)
	}

	prepare := workflow + "/pipeline-runs"
	call(other.cookie, control, "POST", prepare, nil, 404)
	call(viewer.cookie, release, "POST", prepare, nil, 403)
	call(publisher.cookie, release, "POST", prepare, nil, 404)
	call(publisher.cookie, review, "POST", prepare, nil, 403)
	call(publisher.cookie, release, "PUT", workflow, input, 403)
	var count int64
	if err := f.db.Model(&model.PipelineRun{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("拒绝执行后不应产生运行记录，数量 %d，错误 %v", count, err)
	}
	override := func(deny []string) {
		t.Helper()
		call(admin, "", "PUT", "/users/"+publisher.id+"/permissions", map[string]any{"allow": []string{}, "deny": deny}, 204)
	}
	// 显式加入来源项目后仍须切换项目。三个用户保留目标项目权限，检验同一会话下的隔离。
	for _, m := range []member{publisher, viewer, guest} {
		call(admin, "", "PUT", "/projects/"+origin+"/members/"+m.id, nil, 204)
		m.projects[origin] = m.projects[release]
	}
	saveRoles(origin)
	update.RepositoryID = teamRepo
	call(publisher.cookie, origin, "PUT", path, update, 200)
	if err := f.db.Where("uuid = ?", app).Take(&saved).Error; err != nil || saved.Description != update.Description || saved.RepositoryID != teamRepo {
		t.Fatalf("切回来源项目未按权限更新应用 %v", err)
	}
	call(publisher.cookie, release, "POST", prepare, nil, 404)
	runID := operationsID(t, call(publisher.cookie, origin, "POST", prepare, nil, 201), "pipeline_run")
	runPath := "/pipeline-runs/" + runID
	execute := map[string]any{"ref": "refs/heads/main", "commit_sha": sharingCommit, "source_node_id": "source"}
	override([]string{"pipeline_run.execute"})
	call(publisher.cookie, origin, "GET", runPath, nil, 200)
	call(publisher.cookie, origin, "POST", runPath+"/execute", execute, 403)
	override([]string{})
	call(publisher.cookie, origin, "POST", runPath+"/execute", execute, 200)
	var stored model.PipelineRun
	if err := f.db.Where("uuid = ?", runID).Take(&stored).Error; err != nil || stored.Status != model.PipelineRunRunning || stored.CreatedBy != publisher.id ||
		stored.ProjectID != origin || stored.DepartmentID != development || stored.AccessProjectID != "" || stored.ApplicationProjectAssignmentID != "" {
		t.Fatalf("运行归属、操作人或授权记录错误 %v", err)
	}
	call(publisher.cookie, release, "GET", runPath, nil, 404)
	call(publisher.cookie, release, "POST", runPath+"/stop", nil, 404)
	call(viewer.cookie, origin, "GET", runPath, nil, 200)
	call(viewer.cookie, origin, "POST", runPath+"/stop", nil, 403)
	call(guest.cookie, origin, "GET", runPath, nil, 200)
	call(guest.cookie, isolated, "GET", runPath, nil, 404)
	// 仅撤回发起人的发布角色，同项目另一位发布员仍能停止任务。
	publisher.projects[origin] = []string{read}
	saveRoles(origin)
	call(publisher.cookie, origin, "POST", runPath+"/stop", nil, 403)
	call(publisher.cookie, origin, "GET", runPath, nil, 200)
	stopped := call(guest.cookie, origin, "POST", runPath+"/stop", nil, 200)
	if operationsObject(t, stopped, "pipeline_run")["status"] != string(model.PipelineRunCanceled) {
		t.Fatal("发布员未能取消待执行任务")
	}
	call(admin, "", "DELETE", "/projects/"+origin+"/members/"+guest.id, nil, 204)
	call(guest.cookie, origin, "GET", runPath, nil, 403)
	call(guest.cookie, release, "GET", runPath, nil, 404)
	call(admin, "", "DELETE", "/projects/"+release+"/members/"+guest.id, nil, 204)
	call(guest.cookie, release, "GET", runPath, nil, 403)
	call(guest.cookie, isolated, "GET", "/applications", nil, 200)
	assign(review)
	call(publisher.cookie, release, "GET", workflow, nil, 404)
	call(publisher.cookie, release, "GET", runPath, nil, 404)
	call(publisher.cookie, review, "GET", workflow, nil, 404)
	for _, project := range []string{review, release} {
		response := call(publisher.cookie, project, "GET", "/applications", nil, 200)
		var list struct{ Applications []model.Application }
		if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if project == review && (len(list.Applications) != 1 || list.Applications[0].ID != app) {
			t.Fatal("取消发布项目的分配不应影响审阅项目")
		}
		if project == release && len(list.Applications) != 0 {
			t.Fatal("发布项目撤销分配后仍展示应用")
		}
	}
	call(developer.cookie, origin, "GET", runPath, nil, 200)
}
