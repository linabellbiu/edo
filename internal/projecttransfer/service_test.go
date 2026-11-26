package projecttransfer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestMoveApplicationRejectsLegacyEntryAndPreservesHistoryAndConfiguration(t *testing.T) {
	db := testutil.NewDatabase(t)
	svc := New(db, nil)
	source := database.DefaultProjectID(database.DefaultDepartmentID)
	target := uuid.NewString()
	actor := uuid.NewString()
	now := time.Now().UTC()
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: source, DepartmentID: database.DefaultDepartmentID, UserID: actor})
	repo := model.GitRepository{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, Name: "仓库", IsActive: true}
	app := model.Application{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, Name: "应用", RepositoryID: repo.ID}
	wf := model.ReleaseWorkflow{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, Name: "流水线", ApplicationID: app.ID}
	run := model.PipelineRun{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, ApplicationID: app.ID, WorkflowID: wf.ID, Status: model.PipelineRunSucceeded}
	node := model.PipelineNodeRun{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, PipelineRunID: run.ID, NodeID: "node"}
	variable := model.DeliveryVariable{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, ApplicationID: app.ID, Name: "CONFIG", Kind: "env", Usage: "variable"}
	variable.ScopeKey = model.DeliveryVariableScopeKey(source, app.ID, "", variable.Usage, variable.Name)
	revision := model.DeliveryVariableRevision{ID: uuid.NewString(), ProjectID: source, DepartmentID: database.DefaultDepartmentID, VariableID: variable.ID, Version: 1, Value: "保留正文"}
	for _, row := range []any{
		&model.Project{ID: target, DepartmentID: database.DefaultDepartmentID, Name: "接收项目", IsActive: true, CreatedAt: now, UpdatedAt: now},
		&repo, &app, &wf, &run, &node, &variable, &revision,
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	authorizations, audits := 0, 0
	input := Input{TargetProjectID: target, Resources: []Resource{{Kind: "application", ID: app.ID}},
		Authorize: func(*gorm.DB) error { authorizations++; return nil },
		Audit:     func(*gorm.DB, Plan) error { audits++; return errors.New("audit unavailable") },
	}
	for _, bundled := range []bool{false, true} {
		if bundled {
			input.Resources = append(input.Resources, Resource{Kind: "repository", ID: repo.ID})
		}
		preview, err := svc.Preview(ctx, source, input)
		if !errors.Is(err, ErrApplicationAssignmentRequired) || preview.Confirmation != "" || len(preview.Resources) != 0 {
			t.Fatalf("旧应用移动预览仍生成了可提交的计划: %+v %v", preview, err)
		}
		input.Confirmation = "旧客户端缓存的确认"
		if _, err := svc.Move(ctx, source, input); !errors.Is(err, ErrApplicationAssignmentRequired) {
			t.Fatalf("旧确认仍能提交应用或关联资源迁移: %v", err)
		}
	}
	if audits != 0 || authorizations != 0 {
		t.Fatalf("旧应用迁移进入了执行事务: authorizations=%d audits=%d", authorizations, audits)
	}
	for table, id := range map[string]string{"applications": app.ID, "git_repositories": repo.ID, "release_workflows": wf.ID, "pipeline_runs": run.ID, "pipeline_node_runs": node.ID, "delivery_variables": variable.ID, "delivery_variable_revisions": revision.ID} {
		var project string
		if err := db.Table(table).Where("uuid = ?", id).Pluck("project_id", &project).Error; err != nil || project != source {
			t.Fatalf("%s 未保留原项目: project=%s err=%v", table, project, err)
		}
	}
	if err := db.First(&variable, "uuid = ?", variable.ID).Error; err != nil || variable.ScopeKey != model.DeliveryVariableScopeKey(source, app.ID, "", variable.Usage, variable.Name) {
		t.Fatalf("变量作用域被旧应用迁移改变: %v", err)
	}
	if err := db.First(&revision, "uuid = ?", revision.ID).Error; err != nil || revision.Version != 1 || revision.Value != "保留正文" {
		t.Fatalf("变量历史版本或正文被旧应用迁移改变: %v", err)
	}
}
