package deployment

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
)

func TestLocationLabelSeparatesDepartmentsOnSharedHost(t *testing.T) {
	s, db, endpoint := newDeploymentTestService(t)
	shared := LocationRecord{HostName: "共享主机", DeploymentRecord: model.DeploymentRecord{
		ProjectID: "project", ApplicationID: "app", DeploymentPlanID: "plan", TargetID: "target",
		HostID: dockerTestHostID, RuntimeID: endpoint, Platform: model.DeploymentDocker, ContainerName: "api",
	}}
	// 只改变归属部门，验证共用主机甚至目标相同时也不能串用位置名称。
	rows := []LocationRecord{shared, shared, shared}
	rows[0].DepartmentID, rows[1].DepartmentID, rows[2].DepartmentID = "dept-a", "dept-b", "dept-c"
	for i, label := range []string{"A 测试", "B 测试"} {
		row := rows[i]
		if err := db.Create(&model.DeploymentLocationLabel{
			ID: row.locationLabelID(), DepartmentID: row.DepartmentID, ProjectID: row.ProjectID,
			ApplicationID: row.ApplicationID, Label: label,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := range rows {
		rows[i].HostName = "改名后的共享主机"
	}
	if err := s.attachLocationLabels(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].LocationLabel != "A 测试" || rows[1].LocationLabel != "B 测试" || rows[2].LocationLabel != "" {
		t.Fatal("共用主机的不同部门应各自显示位置，未设置时保持为空")
	}
}

func TestLocationLabelFollowsActualPositionAcrossReleases(t *testing.T) {
	s, db, endpoint := newDeploymentTestService(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	app := model.Application{ID: "app", Name: "app", RepositoryID: "repo"}
	target := &model.DeploymentTarget{Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: endpoint, WorkloadName: "api"}
	task := model.WorkflowNode{ID: "publish", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{
		InlineDeploymentPlan: &model.WorkflowDeploymentPlan{Kind: model.DeploymentPlanDocker, DeploymentTarget: target},
	}}
	workflow := model.ReleaseWorkflow{ID: "flow", Name: "发布", ApplicationID: app.ID, Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{task}}}}
	for _, item := range []any{&model.GitRepository{ID: app.RepositoryID, Name: "repo"}, &app, &workflow} {
		must(db.Create(item).Error)
	}
	scope := database.DepartmentScope{DepartmentID: app.DepartmentID, ProjectID: app.ProjectID, UserID: "first"}
	ctx := database.WithDepartmentScope(t.Context(), scope)
	scope.UserID = "second"
	other := database.WithDepartmentScope(t.Context(), scope)
	plan, targetID := model.InlineDeploymentIdentity(workflow.ID, task.ID)
	publish := func(id string, operation model.DeploymentOperation, status model.DeploymentStatus) {
		t.Helper()
		run := model.PipelineRun{ID: "run-" + id, ApplicationID: app.ID, WorkflowID: workflow.ID}
		must(db.Create(&run).Error)
		record := model.DeploymentRecord{ID: id, ApplicationID: app.ID, PipelineRunID: run.ID, WorkflowNodeID: task.ID,
			DeploymentPlanID: plan, TargetID: targetID, Platform: target.Platform, HostID: target.HostID, RuntimeID: target.RuntimeID,
			WorkloadName: target.WorkloadName, DeploymentPlanKind: model.DeploymentPlanDocker, Operation: operation, Status: status}
		must(db.Create(&record).Error)
	}
	expectLabel := func(id, expected string) {
		t.Helper()
		rows, err := s.ListApplicationLocations(other)
		must(err)
		for _, row := range rows {
			if row.ID == id {
				if row.LocationLabel != expected {
					t.Fatalf("位置 %s 名称为 %q，期望 %q", id, row.LocationLabel, expected)
				}
				return
			}
		}
		t.Fatalf("找不到位置 %s", id)
	}
	publish("first", model.DeploymentRelease, model.DeploymentSucceeded)
	must(s.SetLocationLabel(ctx, "first", " A 测试 ", ""))
	expectLabel("first", "A 测试")
	must(db.Model(&workflow).Update("name", "发布改名").Error)
	publish("next", model.DeploymentRelease, model.DeploymentSucceeded)
	expectLabel("next", "A 测试")
	publish("rollback", model.DeploymentRollback, model.DeploymentSucceeded)
	publish("failed", model.DeploymentRelease, model.DeploymentFailed)
	expectLabel("rollback", "A 测试")
	if err := s.SetLocationLabel(ctx, "next", "", "A 测试"); !errors.Is(err, ErrDeploymentNotCurrent) {
		t.Fatalf("旧发布可修改位置名称: %v", err)
	}
	if err := s.SetLocationLabel(ctx, "failed", "", "A 测试"); !errors.Is(err, ErrDeploymentNotCurrent) {
		t.Fatalf("失败记录可修改位置名称: %v", err)
	}
	must(s.SetLocationLabel(other, "rollback", "B 测试", "A 测试"))
	expectLabel("rollback", "B 测试")
	scope.ProjectID = "foreign"
	if err := s.SetLocationLabel(database.WithDepartmentScope(t.Context(), scope), "rollback", "", "B 测试"); !errors.Is(err, ErrDeploymentNotFound) {
		t.Fatalf("跨项目修改成功: %v", err)
	}
	target.WorkloadName = "another"
	must(db.Model(&workflow).Select("Stages").Updates(&workflow).Error)
	if err := s.SetLocationLabel(ctx, "rollback", "", "B 测试"); !errors.Is(err, ErrDeploymentNotCurrent) {
		t.Fatalf("已移走的位置仍能修改: %v", err)
	}
	publish("moved", model.DeploymentRelease, model.DeploymentSucceeded)
	expectLabel("moved", "")
	must(s.SetLocationLabel(ctx, "moved", "B 测试", ""))
	expectLabel("moved", "B 测试")
	must(s.SetLocationLabel(ctx, "moved", "", "B 测试"))
	expectLabel("moved", "")
	expectLabel("rollback", "B 测试")
	must(db.Model(&model.DeploymentRecord{}).Where("uuid = ?", "moved").Update("runtime_deleted_at", time.Now()).Error)
	if err := s.SetLocationLabel(ctx, "moved", "X", ""); !errors.Is(err, ErrRuntimeInstanceRemoved) {
		t.Fatalf("已删除的实例仍能修改: %v", err)
	}
}

func TestLocationLabelSerializesFirstWriteAndFollowsComposeProject(t *testing.T) {
	s, db, _ := newDeploymentTestService(t)
	app := model.Application{ID: "app", Name: "app", RepositoryID: "repo"}
	task := model.WorkflowNode{ID: "deploy", Type: model.WorkflowNodeDeploy, Config: model.WorkflowNodeConfig{
		InlineDeploymentPlan: &model.WorkflowDeploymentPlan{Kind: model.DeploymentPlanComposeStack, DeploymentTarget: &model.DeploymentTarget{
			Platform: model.DeploymentSSH, HostID: dockerTestHostID,
		}},
	}}
	flow := model.ReleaseWorkflow{ID: "flow", Name: "Compose", ApplicationID: app.ID, Stages: []model.WorkflowStage{{Tasks: []model.WorkflowNode{task}}}}
	plan, target := model.InlineDeploymentIdentity(flow.ID, task.ID)
	run := model.PipelineRun{ID: "legacy-run", ApplicationID: app.ID, WorkflowID: flow.ID,
		WorkflowSnapshot: `{"stages":[{"tasks":[{"id":"deploy","config":{"compose":{"resolved_project_name":"demo","project_name":"obsolete"}}}]}]}`}
	record := model.DeploymentRecord{ID: "legacy", PipelineRunID: run.ID, WorkflowNodeID: task.ID, DeploymentPlanID: plan, TargetID: target,
		Platform: model.DeploymentSSH, HostID: dockerTestHostID, DeploymentPlanKind: model.DeploymentPlanComposeStack,
		WorkingDirectory: "/srv/demo", Status: model.DeploymentSucceeded}
	for _, item := range []any{&model.GitRepository{ID: app.RepositoryID, Name: "repo"}, &app, &flow, &run, &record} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: app.DepartmentID, ProjectID: app.ProjectID})
	results := make(chan error, 2)
	for _, value := range []string{"A", "B"} {
		go func() { results <- s.SetLocationLabel(ctx, record.ID, value, "") }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrLocationLabelConflict) {
		t.Fatalf("并发首次命名应成功一次并拒绝过期写入：%v / %v", first, second)
	}
	next := run
	next.ID, next.RowID = "next-run", 0
	if err := db.Create(&next).Error; err != nil {
		t.Fatal(err)
	}
	record.ID, record.RowID, record.ApplicationID, record.PipelineRunID = "next", 0, app.ID, next.ID
	if err := db.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListApplicationLocations(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != record.ID || rows[0].ComposeProject != "demo" || rows[0].LocationLabel == "" {
		t.Fatalf("相同 Compose 项目下一次发布未回读到首次命名: %+v %v", rows, err)
	}
	original := rows[0].locationLabelID()
	rows[0].ComposeProject = "another"
	if rows[0].locationLabelID() == original {
		t.Fatal("同一目标切换 Compose 项目后不应继承原名称")
	}
}

func TestLocationLabelValidationAndVisibility(t *testing.T) {
	if !validLocationLabel(" "+strings.Repeat("测", 40)+" ") || !validLocationLabel("") {
		t.Fatal("应按字符数检查并允许清空")
	}
	if validLocationLabel(strings.Repeat("测", 41)) || validLocationLabel("测试\n") || validLocationLabel("A\u2028B") || validLocationLabel("测试\x00") {
		t.Fatal("超长、换行、控制符必须拒绝")
	}
	row := LocationRecord{LocationDirectory: "private-dir"}
	payload, err := json.Marshal(row)
	if err != nil || strings.Contains(string(payload), "private-dir") || !strings.Contains(string(payload), `"location_label":""`) {
		t.Fatalf("位置须返回空名称，不暴露工作目录: %v", err)
	}
}
