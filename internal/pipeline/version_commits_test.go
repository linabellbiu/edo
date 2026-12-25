package pipeline

import (
	"strings"
	"testing"

	"edo/internal/deployment"
	"edo/internal/model"
)

func TestVersionCommitFollowsBuiltArtifact(t *testing.T) {
	s, db, _, repo := newPipelineTestService(t)
	app := createManualRunTestApplication(t, s, db, repo, "version_commits")
	artifact := createPreviousManualArtifact(t, db, app, strings.Repeat("1", 40))
	build := model.PipelineRun{ID: artifact.PipelineRunID, ApplicationID: app.ID, CommitSHA: strings.Repeat("1", 40), CommitMessage: "修正旧版本"}
	release := model.PipelineRun{ID: "release", ApplicationID: app.ID, CommitSHA: strings.Repeat("2", 40), CommitMessage: "上线新版"}
	otherApp := createManualRunTestApplication(t, s, db, repo, "other_commits")
	wrongApp := model.PipelineRun{ID: "foreign", ApplicationID: otherApp.ID, CommitMessage: "其他应用"}
	current := model.DeploymentRecord{ID: "current", ApplicationID: app.ID, PipelineRunID: release.ID, Status: model.DeploymentSucceeded}
	promoted, restored, unverified, foreign := current, current, current, current
	promoted.ID, promoted.ArtifactID = "promoted", artifact.ID
	promoted.ExpectedImageID = "sha256:" + strings.Repeat("a", 64)
	restored.ID, restored.Operation, restored.ArtifactID = "restored", model.DeploymentRollback, artifact.ID
	unverified.ID, unverified.Operation = "missing", model.DeploymentRollback
	foreign.ID, foreign.PipelineRunID = "other-app", wrongApp.ID
	restoredDocker := unverified
	restoredDocker.ID, restoredDocker.ExpectedImageID, restoredDocker.Status = "restored-docker", promoted.ExpectedImageID, model.DeploymentRunning
	for _, row := range []any{&build, &release, &wrongApp, &promoted, &restored, &unverified, &foreign, &restoredDocker, &current} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	preview := deployment.RollbackPreview{SourceDeploymentID: current.ID, ApplicationID: app.ID,
		StackPreviousID: promoted.ID, StackPrevious: &deployment.RollbackVersion{},
		History: []deployment.RollbackImage{{DeploymentID: restored.ID}, {DeploymentID: unverified.ID}, {DeploymentID: foreign.ID}}}
	if err := s.AttachRollbackCommits(t.Context(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.CurrentVersion.CommitMessage != release.CommitMessage || preview.StackPrevious.CommitMessage != build.CommitMessage ||
		preview.History[0].CommitMessage != build.CommitMessage || preview.History[1].CommitMessage != "" || preview.History[2].CommitMessage != "" {
		t.Fatalf("回退预检未按实际制品来源匹配: %+v", preview)
	}
	docker := deployment.RollbackPreview{Platform: model.DeploymentDocker, SourceDeploymentID: restoredDocker.ID, ApplicationID: app.ID,
		History: []deployment.RollbackImage{{DeploymentID: promoted.ID, RollbackVersion: deployment.RollbackVersion{ImageDisplay: "demo:v1"}}}}
	if err := s.AttachRollbackCommits(t.Context(), &docker); err != nil || docker.CurrentVersion.CommitMessage != build.CommitMessage ||
		docker.CurrentVersion.ImageDisplay != "demo:v1" {
		t.Fatalf("按镜像 ID 回退后未找回原发布说明: %+v %v", docker, err)
	}
	versions, _, err := s.ListApplicationVersions(t.Context(), app.ID, 0)
	if err != nil || len(versions) != 4 || versions[0].CommitMessage != release.CommitMessage || versions[1].CommitMessage != "" ||
		versions[2].CommitMessage != build.CommitMessage || versions[3].CommitMessage != build.CommitMessage {
		t.Fatalf("版本列表与回退预检不一致: %+v %v", versions, err)
	}
}
