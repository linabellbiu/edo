package deployment

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"edo/internal/model"
)

func TestComposeRollbackPreviewAndRevalidation(t *testing.T) {
	s, db, endpointID := newDeploymentTestService(t)
	now := time.Now().UTC()
	source := model.DeploymentRecord{
		ID: "compose-release", TargetID: "compose-target", TargetName: "测试目标", Platform: model.DeploymentDocker, RuntimeID: endpointID,
		RolloutTimeout: 120, Operation: model.DeploymentRelease, Image: "edo.local/api:v2", ExpectedImageID: "sha256:" + strings.Repeat("b", 64),
		PreviousImage: "sha256:" + strings.Repeat("a", 64), DeploymentPlanID: "compose-plan", DeploymentPlanKind: model.DeploymentPlanCompose,
		ComposeYAML: "services:\n  api:\n    image: ${EDO_IMAGE}\n", ComposeService: "api", ComposeTimeout: 120,
		Status: model.DeploymentSucceeded, CreatedAt: now, UpdatedAt: now,
	}
	source.ComposeDigest = model.DeploymentPlanComposeExecutionDigest(source.ComposeYAML, source.ComposeService, source.ComposeTimeout)
	completeDockerRollbackSource(t, s, db, endpointID, &source)
	if err := db.Model(&model.DeploymentPlan{}).Where("uuid = ?", source.DeploymentPlanID).Updates(map[string]any{"kind": source.DeploymentPlanKind, "compose_yaml": source.ComposeYAML, "service_name": source.ComposeService, "timeout_seconds": 120}).Error; err != nil {
		t.Fatal(err)
	}
	var drift atomic.Bool
	var writes atomic.Int32
	hash := sha256.Sum256([]byte(source.TargetID))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.53")
		w.Header().Set("OSType", "linux")
		if r.Method != "GET" && r.Method != "HEAD" {
			writes.Add(1)
			w.WriteHeader(500)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]map[string]string{{"Id": "first"}, {"Id": "second"}})
		case strings.Contains(r.URL.Path, "/containers/"):
			owner := source.ID
			if drift.Load() && strings.Contains(r.URL.Path, "second") {
				owner = "other-release"
			}
			labels := map[string]string{"com.docker.compose.project": fmt.Sprintf("edo-%x", hash[:6]), "com.docker.compose.service": source.ComposeService, "edo.compose.deployment.id": owner}
			_ = json.NewEncoder(w).Encode(map[string]any{"Image": source.ExpectedImageID, "Config": map[string]any{"Image": source.ExpectedImageID, "Labels": labels}, "State": map[string]any{"Running": true}})
		case strings.Contains(r.URL.Path, "/images/"):
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": source.PreviousImage})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpointID).Update("host", "tcp://"+strings.TrimPrefix(server.URL, "http://")).Error; err != nil {
		t.Fatal(err)
	}
	ctx := deploymentExecutionTestContext()
	preview, err := s.RollbackPreview(ctx, source.ID)
	if err != nil || !preview.CanRollback || preview.ComposeService != "api" {
		t.Fatalf("预检错误 %+v %v", preview, err)
	}
	if _, err = s.Rollback(ctx, source.ID, "operator"); !errors.Is(err, ErrRollbackUnavailable) {
		t.Fatalf("缺少明确确认未被拒绝 %v", err)
	}
	confirmation := RollbackConfirmation{ExpectedCurrentImage: preview.CurrentImage, ExpectedTargetImage: preview.TargetImage, ExpectedSourceUpdatedAt: preview.SourceUpdatedAt}
	record, err := s.RollbackChecked(ctx, source.ID, "operator", confirmation)
	if err != nil || !composeRollbackMatches(&source, record) {
		t.Fatalf("未保存回退快照 %+v %v", record, err)
	}
	again, err := s.RollbackChecked(ctx, source.ID, "operator", confirmation)
	if err != nil || again.ID != record.ID {
		t.Fatalf("重复提交没有复用任务 %+v %v", again, err)
	}
	drift.Store(true)
	if err = s.Run(ctx, record.ID); err == nil || writes.Load() != 0 {
		t.Fatalf("副本漂移未被拒绝 %v %d", err, writes.Load())
	}
	var stored model.DeploymentRecord
	if err = db.First(&stored, "uuid = ?", record.ID).Error; err != nil || stored.Status != model.DeploymentFailed || stored.ErrorCode != "compose_verification_failed" {
		t.Fatalf("未在执行前复核 %+v %v", stored, err)
	}
}

func TestComposeRollbackRejectsWeakIdentity(t *testing.T) {
	a := "registry.example.com/api@sha256:" + strings.Repeat("a", 64)
	b := "registry.example.com/api@sha256:" + strings.Repeat("b", 64)
	source := model.DeploymentRecord{DeploymentPlanKind: model.DeploymentPlanCompose, Image: b, PreviousImage: a, ComposeYAML: "services: {}", ComposeService: "api", ComposeTimeout: 120}
	source.ComposeDigest = model.DeploymentPlanComposeExecutionDigest(source.ComposeYAML, source.ComposeService, source.ComposeTimeout)
	if !composeRollbackSnapshot(&source) {
		t.Fatal("拒绝了不可变镜像")
	}
	for _, change := range []func(*model.DeploymentRecord){
		func(r *model.DeploymentRecord) { r.PreviousImage = "repo/app:latest" },
		func(r *model.DeploymentRecord) { r.Image = "repo/app:latest" },
		func(r *model.DeploymentRecord) { r.CommandScript = "exit 0" },
		func(r *model.DeploymentRecord) { r.ComposeYAML += "\n" },
		func(r *model.DeploymentRecord) { r.ComposeService = "other" },
		func(r *model.DeploymentRecord) { r.PreviousImage = r.Image },
	} {
		record := source
		change(&record)
		if composeRollbackSnapshot(&record) {
			t.Fatal("允许不可核验的回退")
		}
	}
}
