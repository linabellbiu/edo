package deployment

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"edo/internal/dockerengine"
	"edo/internal/model"
)

// 使用真实服务、测试数据库和 Docker SDK。清单摘要刻意与本地 ID 不同。
func TestRegistryDockerReleaseAndRollback(t *testing.T) {
	for _, scenario := range []string{"新记录", "旧记录", "镜像核验失败"} {
		t.Run(scenario, func(t *testing.T) {
			service, db, endpointID := newDeploymentTestService(t)
			target := model.DeploymentTarget{
				ID: "registry-target", Name: "仓库发布", Platform: model.DeploymentDocker, IsActive: true,
				EnvironmentID: dockerTestEnvironmentID, HostID: dockerTestHostID, RuntimeID: endpointID,
				WorkloadName: "registry-app", RolloutTimeout: 60,
			}
			plan := model.DeploymentPlan{ID: "registry-plan", Name: "单容器", Kind: model.DeploymentPlanDocker, DeploymentTargetID: target.ID, IsActive: true}
			for _, row := range []any{&target, &plan} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			ref := "registry.example.com/team/app@sha256:"
			oldRef, newRef := ref+strings.Repeat("a", 64), ref+strings.Repeat("b", 64)
			oldID, newID := "sha256:"+strings.Repeat("1", 64), "sha256:"+strings.Repeat("2", 64)
			var mu sync.Mutex
			var config struct {
				Image  string
				Labels map[string]string
			}
			var containerID, runningID string
			resolvedID, repoDigest := newID, newRef
			creates, pulls := 0, 0
			stopped := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("API-Version", "1.53")
				w.Header().Set("OSType", "linux")
				path := r.URL.Path
				if strings.HasSuffix(path, "/_ping") {
					_, _ = w.Write([]byte("OK"))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				write := func(value any) { _ = json.NewEncoder(w).Encode(value) }
				absent := func() {
					w.WriteHeader(http.StatusNotFound)
					write(map[string]string{"message": "not found"})
				}
				switch {
				case strings.HasSuffix(path, "/images/create"):
					pulls++
					write(map[string]string{"status": "downloaded"})
				case strings.HasSuffix(path, "/images/"+newRef+"/json"):
					if pulls == 0 {
						absent()
						return
					}
					write(map[string]any{"Id": resolvedID, "RepoDigests": []string{oldRef, repoDigest}})
				case strings.HasSuffix(path, "/images/"+oldRef+"/json"), strings.HasSuffix(path, "/images/"+oldID+"/json"):
					write(map[string]any{"Id": oldID, "RepoDigests": []string{oldRef}})
				case strings.HasSuffix(path, "/containers/create"):
					stopped = false
					if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
						t.Error(err)
					}
					creates++
					containerID = strings.Repeat(string(rune('a'+creates)), 64)
					switch config.Image {
					case oldRef, oldID:
						runningID = oldID
					case newRef:
						runningID = newID
					default:
						t.Errorf("创建容器使用了未知引用 %q", config.Image)
					}
					if scenario == "镜像核验失败" {
						runningID = newID
					}
					w.WriteHeader(http.StatusCreated)
					write(map[string]string{"Id": containerID})
				case strings.Contains(path, "/containers/") && strings.HasSuffix(path, "/json"):
					if containerID == "" {
						absent()
						return
					}
					state := map[string]any{"Status": "running", "Running": true, "Health": map[string]string{"Status": "healthy"}}
					if stopped {
						state = map[string]any{"Status": "exited", "Running": false}
					}
					write(map[string]any{
						"Id": containerID, "Name": "/" + target.WorkloadName, "Image": runningID, "Config": config,
						"HostConfig": map[string]any{}, "State": state,
					})
				case strings.HasSuffix(path, "/stop"):
					if stopped || !strings.HasSuffix(path, "/containers/"+containerID+"/stop") || r.URL.Query().Get("t") != "10" {
						t.Errorf("未按默认更新策略停止当前容器: %s", r.URL)
					}
					stopped = true
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(path, "/start"), strings.HasSuffix(path, "/rename"), r.Method == http.MethodDelete:
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("意外 Docker 请求 %s %s", r.Method, path)
					absent()
				}
			}))
			t.Cleanup(server.Close)
			if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpointID).Update("host", "tcp://"+strings.TrimPrefix(server.URL, "http://")).Error; err != nil {
				t.Fatal(err)
			}
			dockerConfig, err := dockerengine.NormalizeContainerConfig(model.DockerContainerConfig{})
			if err != nil {
				t.Fatal(err)
			}
			input := RequestInput{
				ApplicationID: deploymentTestApplicationID, TargetID: target.ID, DeploymentPlanID: plan.ID, PlanKind: plan.Kind,
				PipelineRunID: "registry-run-1", WorkflowNodeID: "deploy", Image: oldRef,
				DockerConfig: dockerConfig, DockerConfigDigest: model.DockerContainerConfigDigest(dockerConfig),
			}
			ctx := deploymentPipelineExecutionContext(t, db, &target, input.PipelineRunID)
			first, err := service.RequestSnapshotAndRun(ctx, "operator", target, input)
			if scenario == "镜像核验失败" {
				if err == nil || first == nil || first.Status != model.DeploymentFailed || first.ExpectedImageID != "" || first.ErrorCode != "docker_container_verification_failed" {
					t.Fatalf("实际镜像不符却未拒绝或保存了错误身份 %+v %v", first, err)
				}
				return
			}
			if err != nil || first.ExpectedImageID != oldID || first.PreviousImageID != "" {
				t.Fatalf("首次发布未保存实际 ID %+v %v", first, err)
			}
			input.PipelineRunID, input.Image = "registry-run-2", newRef
			ctx = deploymentPipelineExecutionContext(t, db, &target, input.PipelineRunID)
			second, err := service.RequestSnapshotAndRun(ctx, "operator", target, input)
			if err != nil || second.ExpectedImageID != newID || second.PreviousImageID != oldID || second.Image != newRef || second.PreviousImage != oldRef {
				t.Fatalf("升级后新旧身份错误 %+v %v", second, err)
			}
			reused, err := service.RequestSnapshotAndRun(ctx, "operator", target, input)
			if err != nil || reused.ID != second.ID {
				t.Fatalf("仓库发布重投未复用记录 %+v %v", reused, err)
			}
			input.Image = oldRef
			if _, err = service.RequestSnapshotAndRun(ctx, "operator", target, input); !errors.Is(err, ErrPipelineReleaseConflict) {
				t.Fatalf("相同幂等键接受了不同的清单摘要 %v", err)
			}
			if scenario == "旧记录" {
				if err := db.Model(second).Update("expected_image_id", "").Error; err != nil {
					t.Fatal(err)
				}
				for _, invalid := range []struct{ digest, id string }{
					{oldRef, newID}, {strings.Replace(newRef, "/app@", "/other@", 1), newID}, {newRef, oldID},
				} {
					mu.Lock()
					repoDigest, resolvedID = invalid.digest, invalid.id
					mu.Unlock()
					preview, err := service.RollbackPreview(ctx, second.ID)
					if err != nil || preview.CanRollback || preview.CurrentImageID != "" || preview.Reason == "" {
						t.Fatalf("旧记录错误接受无效仓库、摘要或运行时身份 %+v %v", preview, err)
					}
				}
				mu.Lock()
				repoDigest, resolvedID = newRef, newID
				mu.Unlock()
			}
			preview, err := service.RollbackPreview(ctx, second.ID)
			if err != nil || !preview.CanRollback || preview.CurrentImageID != newID || preview.TargetImageID != oldID {
				t.Fatalf("回退预览身份错误 %+v %v", preview, err)
			}
			confirmation := RollbackConfirmation{ExpectedCurrentImage: preview.CurrentImage, ExpectedTargetImage: preview.TargetImage, ExpectedSourceUpdatedAt: preview.SourceUpdatedAt}
			record, err := service.RollbackChecked(ctx, second.ID, "operator", confirmation)
			if err != nil || record.ExpectedImageID != oldID || record.Image != oldID {
				t.Fatalf("回退未锁定上一容器镜像 ID %+v %v", record, err)
			}
			if err := service.Run(ctx, record.ID); err != nil {
				t.Fatal(err)
			}
			var stored, source model.DeploymentRecord
			if err := db.First(&stored, "uuid = ?", record.ID).Error; err != nil || stored.Status != model.DeploymentSucceeded || stored.PreviousImageID != newID || stored.ExpectedImageID != oldID {
				t.Fatalf("回退后实际身份错误 %+v %v", stored, err)
			}
			if err := db.First(&source, "uuid = ?", second.ID).Error; err != nil || (scenario == "旧记录" && source.ExpectedImageID != "") {
				t.Fatalf("历史记录遭改写 %+v %v", source, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if creates != 3 || pulls != 1 || config.Image != oldID || runningID != oldID {
				t.Fatalf("创建次数、拉取次数或回退镜像不符 %d %d %s %s", creates, pulls, config.Image, runningID)
			}
		})
	}
}
