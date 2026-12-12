package pipeline

import (
	"errors"
	"slices"
	"testing"

	"edo/internal/credential"
	"edo/internal/model"
	"edo/internal/repository"
)

func TestDeliveryProfileAndComposeDraft(t *testing.T) {
	s, db, keys, repoID := newPipelineTestService(t)
	checkout := &composeDetectionCheckout{files: map[string]string{
		"go.mod": "module internal", "deploy/package.json": "{}", "requirements.txt": "SYMLINK",
		"Dockerfile": "build", "docker-compose.yaml": "secret", "secret.env": "password",
	}}
	s.repositories = repository.NewService(db, keys, credential.NewService(db, keys), checkout, repository.WithCheckoutDirectory(t.TempDir()))
	authorizeRegistryTestActors(t, s, "admin")
	ctx := deliveryTestContext()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "delivery_profile", RepositoryID: repoID, EmptyWorkflow: true})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := s.DetectDeliveryProfile(ctx, app.ID, "")
	if err != nil || profile.ComposePath != "docker-compose.yaml" || !slices.Equal(profile.Markers, []string{"go.mod", "Dockerfile"}) || profile.Ref != "refs/heads/main" || checkout.calls != 1 {
		t.Fatalf("标志或检出次数错误: %+v %v", profile, err)
	}
	input := WorkflowCreateInput{PresetKey: "docker-compose", Draft: true, ComposePath: profile.ComposePath}
	result, err := s.CreateApplicationWorkflow(ctx, app.ID, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	task := workflowTasks(result.Workflow.Stages)[1]
	if result.Workflow.IsActive || task.Config.ComposeSource == nil || task.Config.ComposeSource.Path != profile.ComposePath {
		t.Fatal("未将仓库 Compose 文件写入停用草稿")
	}
	input.ComposePath = "../private.yaml"
	if _, err = s.CreateApplicationWorkflow(ctx, app.ID, "admin", input); !errors.Is(err, ErrComposeSource) {
		t.Fatal(err)
	}
	input.ComposePath = profile.ComposePath
	input.PresetKey = "go-host"
	if _, err = s.CreateApplicationWorkflow(ctx, app.ID, "admin", input); !errors.Is(err, ErrComposeSource) {
		t.Fatal(err)
	}
}

func TestDeliveryProjectTemplateCreatesInactiveDraft(t *testing.T) {
	s, db, _, repoID := newPipelineTestService(t)
	ctx := deliveryTestContext()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "market_app", RepositoryID: repoID, EmptyWorkflow: true})
	if err != nil {
		t.Fatal(err)
	}
	definition, _ := BuiltinDelivery(model.DeploymentPlanDocker)
	created, err := s.CreateWorkflowTemplate(ctx, "admin", WorkflowTemplateInput{WorkflowInput: WorkflowInput{Name: "应用构建", SchemaVersion: model.WorkflowSchemaVersion, Source: definition.Source, Stages: []model.WorkflowStage{{ID: "test", Name: "测试", Tasks: []model.WorkflowNode{{ID: "script", Name: "检查", Type: model.WorkflowNodeShell, Config: model.WorkflowNodeConfig{Script: "echo hello", RuntimeImage: "alpine:3.22", TimeoutSeconds: 300}}}}}, Activate: true}})
	if err != nil {
		t.Fatal(err)
	}
	input := WorkflowCreateInput{Draft: true, WorkflowTemplateID: created.WorkflowTemplate.ID, ExpectedTemplateRevision: created.WorkflowTemplate.Revision}
	result, err := s.CreateApplicationWorkflow(ctx, app.ID, "admin", input)
	if err != nil {
		t.Fatal(err)
	}
	var stored model.ReleaseWorkflow
	if err = db.First(&stored, "uuid = ?", result.Workflow.ID).Error; err != nil || stored.IsActive || stored.WorkflowTemplateID != input.WorkflowTemplateID || stored.WorkflowTemplateRevision != input.ExpectedTemplateRevision || !created.WorkflowTemplate.IsActive {
		t.Fatalf("草稿身份或启用状态不符: %+v %v", stored, err)
	}
	input.ExpectedTemplateRevision++
	if _, err = s.CreateApplicationWorkflow(ctx, app.ID, "admin", input); !errors.Is(err, ErrWorkflowRevisionConflict) {
		t.Fatal(err)
	}
}
