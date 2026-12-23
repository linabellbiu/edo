package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"edo/internal/access"
	"edo/internal/cicd"
	"edo/internal/database"
	"edo/internal/model"
)

func projectGrantRequest(t *testing.T, f *streamBoundaryFixture, actor *http.Cookie, method, path string, input any, want int, output any) {
	t.Helper()
	r := performJSONRequest(t, f.router, method, "/api/v1"+path, input, actor)
	if r.Code != want {
		var problem struct{ Code, Message string }
		_ = json.Unmarshal(r.Body.Bytes(), &problem)
		t.Fatalf("%s %s 状态为 %d，预期 %d，%s %s", method, path, r.Code, want, problem.Code, problem.Message)
	}
	if output != nil {
		if err := json.Unmarshal(r.Body.Bytes(), output); err != nil {
			t.Fatalf("%s %s 响应解析失败 %v", method, path, err)
		}
	}
}

func assertDepartmentMemberProjects(t *testing.T, f *streamBoundaryFixture, actor *http.Cookie, want ...string) {
	t.Helper()
	var result struct{ Projects []model.Project }
	projectGrantRequest(t, f, actor, http.MethodGet, "/projects", nil, http.StatusOK, &result)
	ids := make([]string, 0, len(result.Projects))
	for _, project := range result.Projects {
		ids = append(ids, project.ID)
	}
	slices.Sort(ids)
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Fatalf("用户可进入的项目不符，实际 %v，预期 %v", ids, want)
	}
}

func TestProjectSelectorAccessSources(t *testing.T) {
	f := newStreamBoundaryFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	department := createDepartmentForHTTPTest(t, f.router, admin, "测试")
	project := createOrdinaryProjectForHTTPTest(t, f.router, admin, "测试", department)
	id := createUserForHTTPTest(t, f.router, admin, "project-selector", department, nil)
	reader := loginForDepartmentTest(t, f.router, "project-selector")
	check := func(projectID string, direct, inherited bool) {
		t.Helper()
		var result struct {
			Projects []struct {
				ID         string `json:"id"`
				Owner      string `json:"department_name"`
				Direct     bool   `json:"direct_access"`
				Department bool   `json:"department_access"`
			}
		}
		projectGrantRequest(t, f, reader, http.MethodGet, "/projects", nil, http.StatusOK, &result)
		if len(result.Projects) != 1 {
			t.Fatalf("项目列表应只包含当前用户可进入的一个项目，实际 %+v", result.Projects)
		}
		got := result.Projects[0]
		if got.ID != projectID || got.Direct != direct || got.Department != inherited || (projectID == project && got.Owner != "测试") {
			t.Fatalf("项目 %s 预期个人直授 %t、部门继承 %t，实际 %+v", projectID, direct, inherited, got)
		}
	}
	member := "/projects/" + project + "/members/" + id
	group := "/projects/" + project + "/departments/" + department
	check(database.GlobalDefaultProjectID(), false, false)
	projectGrantRequest(t, f, admin, http.MethodPut, member, nil, http.StatusNoContent, nil)
	check(project, true, false)
	projectGrantRequest(t, f, admin, http.MethodPut, group, nil, http.StatusNoContent, nil)
	check(project, true, true)
	projectGrantRequest(t, f, admin, http.MethodDelete, member, nil, http.StatusNoContent, nil)
	check(project, false, true)
	projectGrantRequest(t, f, admin, http.MethodDelete, group, nil, http.StatusNoContent, nil)
	check(database.GlobalDefaultProjectID(), false, false)
}

func TestProjectDepartmentMembershipAndConfigurationAccess(t *testing.T) {
	f := newDeliveryVariableProjectFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	first := createDepartmentForHTTPTest(t, f.router, admin, "交付一部")
	second := createDepartmentForHTTPTest(t, f.router, admin, "交付二部")
	project := f.project.ID
	other := createOrdinaryProjectForHTTPTest(t, f.router, admin, "二部独立项目", second)
	base := "/projects/" + project
	role := createRoleForHTTPTest(t, f.router, admin, "department-config-reader", []string{"project.read", "delivery_variable.read"})
	createReader := func(name, department string) (string, *http.Cookie) {
		t.Helper()
		id := createUserForHTTPTest(t, f.router, admin, name, department, []string{role})
		return id, loginForDepartmentTest(t, f.router, name)
	}
	for id, value := range map[string]string{project: "scope: shared", other: "scope: second"} {
		input := cicd.VariableInput{Name: "settings.yaml", Kind: "config_yaml", Usage: "deploy", Value: new(value), IsActive: true}
		projectGrantRequest(t, f, admin, http.MethodPost, "/delivery-variables?project_id="+id, input, http.StatusOK, nil)
	}
	config := func(user *http.Cookie, id, want string) {
		t.Helper()
		path := "/delivery-variables?project_id=" + id
		if want == "" {
			projectGrantRequest(t, f, user, http.MethodGet, path, nil, http.StatusForbidden, nil)
			return
		}
		var result struct{ Variables []cicd.VariableView }
		projectGrantRequest(t, f, user, http.MethodGet, path, nil, http.StatusOK, &result)
		if len(result.Variables) != 1 || result.Variables[0].ProjectID != id || result.Variables[0].Value == nil || *result.Variables[0].Value != want {
			t.Fatal("配置正文与当前成员的项目范围不符")
		}
	}
	existingID, existing := createReader("existing-reader", first)
	individualID, individual := createReader("individual-reader", f.project.DepartmentID)
	assertDepartmentMemberProjects(t, f, existing, database.GlobalDefaultProjectID())
	assertDepartmentMemberProjects(t, f, individual, database.GlobalDefaultProjectID())
	config(existing, project, "")

	for _, dept := range []string{first, second, first} {
		projectGrantRequest(t, f, admin, http.MethodPut, base+"/departments/"+dept, nil, http.StatusNoContent, nil)
	}
	projectGrantRequest(t, f, admin, http.MethodPut, "/projects/"+other+"/departments/"+second, nil, http.StatusNoContent, nil)
	var created struct{ User managedUserResponse }
	projectGrantRequest(t, f, admin, http.MethodPost, "/users", map[string]any{
		"username": "late-reader", "nickname": "late-reader", "password": "correct horse battery staple",
		"department_id": first, "role_ids": []string{role},
	}, http.StatusCreated, &created)
	if created.User.ID == "" || len(created.User.ProjectIDs) != 0 || !slices.Equal(created.User.InheritedProjectIDs, []string{project}) {
		t.Fatal("新成员的创建响应应直接列出部门继承项目，不产生个人直授")
	}
	lateID, late := created.User.ID, loginForDepartmentTest(t, f.router, "late-reader")
	secondID, secondReader := createReader("second-reader", second)
	for _, actor := range []*http.Cookie{existing, late} {
		assertDepartmentMemberProjects(t, f, actor, project)
		config(actor, project, "scope: shared")
		config(actor, other, "")
	}
	assertDepartmentMemberProjects(t, f, secondReader, project, other)
	config(secondReader, other, "scope: second")
	// 归属部门不代表整部门授权，只有被单独指定的人得到访问资格。
	assertDepartmentMemberProjects(t, f, individual, database.GlobalDefaultProjectID())
	for _, id := range []string{existingID, individualID} {
		projectGrantRequest(t, f, admin, http.MethodPut, base+"/members/"+id, nil, http.StatusNoContent, nil)
	}
	assertDepartmentMemberProjects(t, f, existing, project)
	assertDepartmentMemberProjects(t, f, individual, project)
	config(individual, project, "scope: shared")
	var detail struct {
		Members []struct {
			ID         string `json:"user_id"`
			Direct     bool   `json:"direct_access"`
			Department bool   `json:"department_access"`
		}
		Departments []struct {
			ID       string
			Assigned bool
		}
	}
	projectGrantRequest(t, f, admin, http.MethodGet, base, nil, http.StatusOK, &detail)
	sources := map[string][2]bool{
		f.admin.ID: {true, false}, f.user.ID: {true, false}, individualID: {true, false},
		existingID: {true, true}, lateID: {false, true}, secondID: {false, true},
	}
	for _, member := range detail.Members {
		if want, ok := sources[member.ID]; !ok || want != [2]bool{member.Direct, member.Department} {
			t.Fatalf("项目成员重复或授权来源不符 %+v", member)
		}
		delete(sources, member.ID)
	}
	if len(sources) != 0 {
		t.Fatalf("项目成员遗漏或重复，缺少 %v，总数 %d", sources, len(detail.Members))
	}
	var assigned []string
	for _, dept := range detail.Departments {
		if dept.Assigned {
			assigned = append(assigned, dept.ID)
		}
	}
	if len(assigned) != 2 || !slices.Contains(assigned, first) || !slices.Contains(assigned, second) {
		t.Fatalf("项目已分配的部门不符 %v", assigned)
	}
	type userProjects struct {
		ID        string
		Direct    []string `json:"project_ids"`
		Inherited []string `json:"inherited_project_ids"`
	}
	var directory struct{ Users []userProjects }
	projectGrantRequest(t, f, admin, http.MethodGet, "/users", nil, http.StatusOK, &directory)
	idx := slices.IndexFunc(directory.Users, func(item userProjects) bool { return item.ID == lateID })
	if idx < 0 || len(directory.Users[idx].Direct) != 0 || !slices.Equal(directory.Users[idx].Inherited, []string{project}) {
		t.Fatal("用户编辑页不能将部门继承的项目回填为个人直授")
	}
	// 个人拒绝在继承项目中同样生效，更新个人项目也不得覆盖部门继承。
	edit := map[string][]string{"role_ids": {role}, "allow": {}, "deny": {"delivery_variable.read"}, "project_ids": {}}
	projectGrantRequest(t, f, admin, http.MethodPut, "/users/"+lateID+"/access", edit, http.StatusNoContent, nil)
	assertDepartmentMemberProjects(t, f, late, project)
	config(late, project, "")
	edit["deny"] = []string{}
	projectGrantRequest(t, f, admin, http.MethodPut, "/users/"+lateID+"/access", edit, http.StatusNoContent, nil)
	config(late, project, "scope: shared")

	for range 2 {
		projectGrantRequest(t, f, admin, http.MethodDelete, base+"/departments/"+first, nil, http.StatusNoContent, nil)
	}
	assertDepartmentMemberProjects(t, f, late, database.GlobalDefaultProjectID())
	config(late, project, "")
	assertDepartmentMemberProjects(t, f, existing, project)
	config(existing, project, "scope: shared")
	config(secondReader, project, "scope: shared")
	projectGrantRequest(t, f, admin, http.MethodDelete, base+"/members/"+existingID, nil, http.StatusNoContent, nil)
	assertDepartmentMemberProjects(t, f, existing, database.GlobalDefaultProjectID())
	config(existing, project, "")
	config(individual, project, "scope: shared")

	move := func(dept string) *http.Cookie {
		t.Helper()
		projectGrantRequest(t, f, admin, http.MethodPut, "/users/"+lateID+"/department", map[string]string{"department_id": dept}, http.StatusNoContent, nil)
		return loginForDepartmentTest(t, f.router, "late-reader")
	}
	moved := move(second)
	assertDepartmentMemberProjects(t, f, moved, project, other)
	config(moved, other, "scope: second")
	projectGrantRequest(t, f, admin, http.MethodPut, base+"/members/"+lateID, nil, http.StatusNoContent, nil)
	moved = move(first)
	assertDepartmentMemberProjects(t, f, moved, project)
	config(moved, project, "scope: shared")
	config(moved, other, "")
}

func TestDepartmentProjectSourcesFollowDirectMembers(t *testing.T) {
	f := newStreamBoundaryFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	dept := createDepartmentForHTTPTest(t, f.router, admin, "协作团队")
	project := f.project.ID
	other := createOrdinaryProjectForHTTPTest(t, f.router, admin, "团队自有项目", dept)
	path := "/departments/" + dept + "/projects"
	first := createUserForHTTPTest(t, f.router, admin, "alpha-direct", dept, nil)
	second := createUserForHTTPTest(t, f.router, admin, "beta-direct", dept, nil)
	createUserForHTTPTest(t, f.router, admin, "team-only", dept, nil)
	reader := loginForDepartmentTest(t, f.router, "team-only")
	check := func(assigned bool, want ...string) {
		t.Helper()
		var result struct {
			Projects []access.DepartmentProjectChoice
		}
		projectGrantRequest(t, f, f.cookie, http.MethodGet, path, nil, http.StatusOK, &result)
		if len(result.Projects) != 1 || result.Projects[0].ID != project ||
			result.Projects[0].Assigned != assigned || !slices.Equal(result.Projects[0].DirectUsernames, want) {
			t.Fatalf("部门授权与个人直授应独立显示，且仅限本部门和可管理项目：%+v", result.Projects)
		}
	}
	grant := "/projects/" + project + "/departments/" + dept
	projectGrantRequest(t, f, admin, http.MethodPut, "/projects/"+other+"/members/"+first, nil, http.StatusNoContent, nil)
	for _, id := range []string{second, first} {
		projectGrantRequest(t, f, admin, http.MethodPut, "/projects/"+project+"/members/"+id, nil, http.StatusNoContent, nil)
	}
	check(false, "alpha-direct", "beta-direct")
	assertDepartmentMemberProjects(t, f, reader, database.GlobalDefaultProjectID())
	projectGrantRequest(t, f, admin, http.MethodPut, grant, nil, http.StatusNoContent, nil)
	check(true, "alpha-direct", "beta-direct")
	assertDepartmentMemberProjects(t, f, reader, project)
	projectGrantRequest(t, f, admin, http.MethodDelete, grant, nil, http.StatusNoContent, nil)
	check(false, "alpha-direct", "beta-direct")
	assertDepartmentMemberProjects(t, f, reader, database.GlobalDefaultProjectID())
	projectGrantRequest(t, f, admin, http.MethodPut, "/users/"+second+"/department", map[string]string{"department_id": f.user.DepartmentID}, http.StatusNoContent, nil)
	check(false, "alpha-direct")
	projectGrantRequest(t, f, admin, http.MethodDelete, "/projects/"+project+"/members/"+first, nil, http.StatusNoContent, nil)
	check(false)
}

func TestProjectDepartmentBatchScopeAndConflict(t *testing.T) {
	f := newStreamBoundaryFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	dept := createDepartmentForHTTPTest(t, f.router, admin, "协作部门")
	path := "/departments/" + dept + "/projects"
	local := f.project.ID
	foreign := createOrdinaryProjectForHTTPTest(t, f.router, admin, "仅限外部管理", dept)
	manager := f.cookie
	createUserForHTTPTest(t, f.router, admin, "department-member", dept, nil)
	member := loginForDepartmentTest(t, f.router, "department-member")
	input := func(oldIDs, newIDs []string) map[string][]string {
		return map[string][]string{"previous_project_ids": oldIDs, "project_ids": newIDs}
	}
	assign := input([]string{}, []string{local, foreign})
	projectGrantRequest(t, f, member, http.MethodGet, path, nil, http.StatusForbidden, nil)
	projectGrantRequest(t, f, member, http.MethodPut, path, assign, http.StatusForbidden, nil)
	projectGrantRequest(t, f, admin, http.MethodPut, "/projects/"+database.GlobalDefaultProjectID()+"/departments/"+dept, nil, http.StatusBadRequest, nil)
	projectGrantRequest(t, f, manager, http.MethodPut, "/projects/"+local+"/departments/"+f.user.DepartmentID, nil, http.StatusForbidden, nil)
	projectGrantRequest(t, f, manager, http.MethodPut, "/departments/"+f.user.DepartmentID+"/projects", input([]string{}, []string{local}), http.StatusForbidden, nil)
	assertDepartmentMemberProjects(t, f, member, database.GlobalDefaultProjectID())

	projectGrantRequest(t, f, admin, http.MethodPut, path, assign, http.StatusNoContent, nil)
	assertDepartmentMemberProjects(t, f, member, local, foreign)
	var child struct{ Department model.Department }
	projectGrantRequest(t, f, admin, http.MethodPost, "/departments", map[string]string{"name": "下级部门", "parent_id": dept}, http.StatusCreated, &child)
	if child.Department.ID == "" || child.Department.ParentID != dept {
		t.Fatal("下级部门关系未建立")
	}
	createUserForHTTPTest(t, f.router, admin, "child-member", child.Department.ID, nil)
	childMember := loginForDepartmentTest(t, f.router, "child-member")
	assertDepartmentMemberProjects(t, f, childMember, database.GlobalDefaultProjectID())
	projectGrantRequest(t, f, admin, http.MethodPut, path, input([]string{}, []string{foreign}), http.StatusConflict, nil)
	assertDepartmentMemberProjects(t, f, member, local, foreign)
	projectGrantRequest(t, f, member, http.MethodDelete, "/projects/"+local+"/departments/"+dept, nil, http.StatusForbidden, nil)
	var restricted struct{ Members, Users, Departments []any }
	projectGrantRequest(t, f, member, http.MethodGet, "/projects/"+local, nil, http.StatusOK, &restricted)
	if len(restricted.Members)+len(restricted.Users)+len(restricted.Departments) != 0 {
		t.Fatal("普通成员不应看到授权管理目录")
	}

	// 仅可管理本部门项目的人，看不到其他项目，撤销也只作用于可管理集合。
	var directory struct {
		Projects []struct {
			ID, Name string
			Assigned bool
		}
	}
	projectGrantRequest(t, f, manager, http.MethodGet, path, nil, http.StatusOK, &directory)
	if len(directory.Projects) != 1 || directory.Projects[0].ID != local || !directory.Projects[0].Assigned {
		t.Fatalf("受限项目管理目录不符 %+v", directory.Projects)
	}
	projectGrantRequest(t, f, manager, http.MethodPut, path, input([]string{local}, []string{}), http.StatusNoContent, nil)
	assertDepartmentMemberProjects(t, f, member, foreign)
	projectGrantRequest(t, f, admin, http.MethodPut, path, input([]string{foreign}, []string{}), http.StatusNoContent, nil)
	assertDepartmentMemberProjects(t, f, member, database.GlobalDefaultProjectID())
}

func TestProjectDepartmentIndependentAuthorizationKeepsOnlyContinuousMembership(t *testing.T) {
	f := newDeliveryVariableProjectFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	dept := createDepartmentForHTTPTest(t, f.router, admin, "独立授权部门")
	base := "/projects/" + f.project.ID
	grant := base + "/departments/" + dept
	role := createRoleForHTTPTest(t, f.router, admin, "department-project-viewer", []string{"delivery_variable.read"})
	id := createUserForHTTPTest(t, f.router, admin, "independent-reader", dept, []string{role})
	moverID := createUserForHTTPTest(t, f.router, admin, "independent-mover", dept, []string{role})
	member := loginForDepartmentTest(t, f.router, "independent-reader")
	projectGrantRequest(t, f, admin, http.MethodPut, grant, nil, http.StatusNoContent, nil)
	var preview access.ProjectAuthorizationView
	projectGrantRequest(t, f, admin, http.MethodGet, base+"/authorization", nil, http.StatusOK, &preview)
	input := access.ProjectAuthorizationInput{Revision: preview.Revision, Members: preview.Members}
	projectGrantRequest(t, f, admin, http.MethodPut, base+"/authorization", input, http.StatusOK, nil)
	check := func(actor *http.Cookie, want int) {
		t.Helper()
		assertDepartmentMemberProjects(t, f, actor, f.project.ID)
		projectGrantRequest(t, f, actor, http.MethodGet, "/delivery-variables?project_id="+f.project.ID, nil, want, nil)
	}
	// 转入同样拥有此项目的部门，成员身份连续。转入未授权部门再调回，原独立授权不恢复。
	other := createDepartmentForHTTPTest(t, f.router, admin, "并行授权部门")
	projectGrantRequest(t, f, admin, http.MethodPut, base+"/departments/"+other, nil, http.StatusNoContent, nil)
	move := func(target string) *http.Cookie {
		t.Helper()
		projectGrantRequest(t, f, admin, http.MethodPut, "/users/"+moverID+"/department", map[string]string{"department_id": target}, http.StatusNoContent, nil)
		return loginForDepartmentTest(t, f.router, "independent-mover")
	}
	check(move(other), http.StatusOK)
	assertDepartmentMemberProjects(t, f, move(f.project.DepartmentID), database.GlobalDefaultProjectID())
	check(move(dept), http.StatusForbidden)
	check(member, http.StatusOK)
	for _, via := range []string{base + "/members/" + id, grant} {
		projectGrantRequest(t, f, admin, http.MethodPut, base+"/members/"+id, nil, http.StatusNoContent, nil)
		projectGrantRequest(t, f, admin, http.MethodDelete, via, nil, http.StatusNoContent, nil)
		check(member, http.StatusOK)
	}
	// 用户编辑页只取消个人直授，同样保留成员的独立授权。
	projectGrantRequest(t, f, admin, http.MethodPut, grant, nil, http.StatusNoContent, nil)
	edit := map[string][]string{"role_ids": {role}, "allow": {}, "deny": {}, "project_ids": {}}
	projectGrantRequest(t, f, admin, http.MethodPut, "/users/"+id+"/access", edit, http.StatusNoContent, nil)
	check(member, http.StatusOK)
	// 失去最后一个来源后，新加入的独立项目成员不能自动拿回此前的独立角色。
	projectGrantRequest(t, f, admin, http.MethodDelete, grant, nil, http.StatusNoContent, nil)
	assertDepartmentMemberProjects(t, f, member, database.GlobalDefaultProjectID())
	projectGrantRequest(t, f, admin, http.MethodPut, grant, nil, http.StatusNoContent, nil)
	check(member, http.StatusForbidden)
}

func TestProjectDepartmentRevokeClosesStateWebSocket(t *testing.T) {
	f := newStreamBoundaryFixture(t)
	admin := loginForDepartmentTest(t, f.router, f.admin.Username)
	dept := createDepartmentForHTTPTest(t, f.router, admin, "状态订阅部门")
	role := createRoleForHTTPTest(t, f.router, admin, "department-subscriber", []string{"application.read"})
	id := createUserForHTTPTest(t, f.router, admin, "department-subscriber", dept, []string{role})
	member := loginForDepartmentTest(t, f.router, "department-subscriber")
	direct := "/projects/" + f.project.ID + "/members/" + id
	grant := "/projects/" + f.project.ID + "/departments/" + dept
	projectGrantRequest(t, f, admin, http.MethodPut, direct, nil, http.StatusNoContent, nil)
	server := httptest.NewServer(f.router)
	t.Cleanup(server.Close)
	header := http.Header{"Cookie": {member.String()}, "X-EDO-Project-ID": {f.project.ID}}
	dialer := websocket.Dialer{Subprotocols: []string{stateSubprotocol}, HandshakeTimeout: 3 * time.Second}
	conn, _, err := dialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/events/ws", header)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetReadDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var event stateEvent
	if err := conn.ReadJSON(&event); err != nil || event.Type != "resync" {
		t.Fatalf("状态订阅未就绪 %v %v", event, err)
	}
	assertChanged := func() {
		t.Helper()
		f.deps.Realtime.Changed(f.scope(), "applications", "")
		for {
			var update stateEvent
			if err := conn.ReadJSON(&update); err != nil {
				t.Fatalf("成员未收到项目变更 %v", err)
			}
			if update.Type == "resync" {
				continue
			}
			if update.Type != "changed" || !slices.Contains(update.Resources, "applications") {
				t.Fatalf("项目变更类型异常 %v", update)
			}
			return
		}
	}
	assertChanged()
	projectGrantRequest(t, f, admin, http.MethodPut, grant, nil, http.StatusNoContent, nil)
	projectGrantRequest(t, f, admin, http.MethodDelete, direct, nil, http.StatusNoContent, nil)
	assertChanged()
	projectGrantRequest(t, f, admin, http.MethodDelete, grant, nil, http.StatusNoContent, nil)
	f.deps.Realtime.Changed(f.scope(), "applications", "")
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatalf("部门项目取消后长连接未按授权策略关闭 %v", err)
	}
}
