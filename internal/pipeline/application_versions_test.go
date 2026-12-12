package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"edo/internal/model"
)

func TestVersionPromotionPreservesGatesAndArtifact(t *testing.T) {
	t.Run("历史发布", func(t *testing.T) { testVersionPromotion(t, false) })
	t.Run("已核验 Docker 镜像", func(t *testing.T) { testVersionPromotion(t, true) })
}

func testVersionPromotion(t *testing.T, resolved bool) {
	s, db, _, repo := newPipelineTestService(t)
	app := createManualRunTestApplication(t, s, db, repo, "version_promotion")
	workflow := app.Workflow
	workflow.IsActive = true
	workflow.Stages = append(workflow.Stages[:1:1], workflow.Stages[2:]...)
	if err := db.Save(workflow).Error; err != nil {
		t.Fatal(err)
	}
	stored := createPreviousManualArtifact(t, db, app, strings.Repeat("4", 40))
	var registry model.ImageRegistry
	if err := db.First(&registry).Error; err != nil {
		t.Fatal(err)
	}
	stored.StorageKind = model.ArtifactStorageKindRegistry
	stored.ImageRegistryID = registry.ID
	stored.ImageRef = "registry.example.com/edo/app@" + stored.Digest
	stored.RuntimeID, stored.LocalImageID = "", ""
	if err := db.Save(stored).Error; err != nil {
		t.Fatal(err)
	}
	source := model.DeploymentRecord{ID: "source", TargetID: "different-target", ApplicationID: app.ID, PipelineRunID: stored.PipelineRunID, ArtifactID: stored.ID, Status: model.DeploymentSucceeded, Image: stored.ImageRef}
	if resolved {
		source.Platform, source.DeploymentPlanKind, source.Operation = model.DeploymentDocker, model.DeploymentPlanDocker, model.DeploymentRelease
		source.ExpectedImageID = "sha256:" + strings.Repeat("9", 64)
	}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	run := model.PipelineRun{ID: source.PipelineRunID, ApplicationID: app.ID, Status: model.PipelineRunSucceeded, CreatedAt: time.Now(), CreatedBy: "admin"}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	versions, _, err := s.ListApplicationVersions(ctx, app.ID, 0)
	if err != nil || len(versions) != 1 || versions[0].Image != stored.ImageRef || versions[0].Digest != stored.Digest || versions[0].CommitSHA != strings.Repeat("4", 40) {
		t.Fatalf("版本来源错误 %+v %v", versions, err)
	}
	if records, _, err := s.ListApplicationVersions(ctx, "other", 0); err != nil || len(records) != 0 {
		t.Fatalf("跨应用返回版本 %+v %v", records, err)
	}
	req := VersionPromotion{WorkflowID: workflow.ID}
	preview, _, err := s.PromoteVersion(ctx, app.ID, source.ID, "admin", req, true)
	if err != nil || len(preview.Gates) != 2 || len(preview.Targets) != 1 {
		t.Fatalf("预览失败 %+v %v", preview, err)
	}
	req.Confirmation = preview.Confirmation + "x"
	if _, _, err := s.PromoteVersion(ctx, app.ID, source.ID, "admin", req, false); !errors.Is(err, ErrPromotionChanged) {
		t.Fatalf("确认不匹配未阻断 %v", err)
	}
	req.Confirmation = preview.Confirmation
	_, created, err := s.PromoteVersion(ctx, app.ID, source.ID, "admin", req, false)
	if err != nil || created.Status != model.PipelineRunAwaitingApproval || created.ArtifactID != stored.ID || created.ExecutionJobID != "" {
		t.Fatalf("晋级未保留审核 %+v %v", created, err)
	}
	_, again, err := s.PromoteVersion(ctx, app.ID, source.ID, "admin", req, false)
	if err != nil || again.ID != created.ID {
		t.Fatalf("重复提交未复用运行 %+v %v", again, err)
	}
	for _, kind := range []string{"compose_stack", "image", "tag"} {
		broken := source
		switch kind {
		case "compose_stack":
			broken.DeploymentPlanKind = model.DeploymentPlanComposeStack
		case "image":
			broken.Image = "registry.example.com/edo/app@sha256:" + strings.Repeat("c", 64)
		case "tag":
			broken.Image = "registry.example.com/edo/app:latest"
		}
		if err := s.checkPromotionArtifact(ctx, broken, *stored); !errors.Is(err, ErrPromotionUnavailable) {
			t.Fatalf("来源异常未阻断 %s %v", kind, err)
		}
	}
	if err := db.Model(&source).Update("target_id", preview.Targets[0].ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PromoteVersion(ctx, app.ID, source.ID, "admin", req, true); !errors.Is(err, ErrPromotionTarget) {
		t.Fatalf("同目标未阻断 %v", err)
	}
}
