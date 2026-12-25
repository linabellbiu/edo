package dockerengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"edo/internal/model"
)

func TestDockerUpdateSettingsPreserveOldSnapshotsAndLaunchConfig(t *testing.T) {
	legacy, err := NormalizeContainerConfig(model.DockerContainerConfig{})
	if err != nil || !legacy.ForceUpdateEnabled() {
		t.Fatalf("旧方案应默认开启强制更新: %v", err)
	}
	raw, err := json.Marshal(legacy)
	if err != nil || strings.Contains(string(raw), "force_update") || strings.Contains(string(raw), "update_script") {
		t.Fatalf("旧方案不能追加字段改变快照摘要: %s %v", raw, err)
	}
	const stop = `docker stop --timeout 20 "${EDO_CONTAINER_ID}"`
	for _, cfg := range []model.DockerContainerConfig{
		{Command: []string{"sleep", "300"}, PortMappings: []model.DockerPortMapping{{HostPort: 8080, ContainerPort: 80}}},
		{DeploymentScript: `docker run -d --name ${EDO_CONTAINER_NAME} ${EDO_IMAGE}`},
	} {
		cfg.UpdateScript, cfg.ForceUpdate = " "+stop+" ", new(false)
		got, err := NormalizeContainerConfig(cfg)
		*cfg.ForceUpdate = true
		if err != nil || got.ForceUpdateEnabled() || got.UpdateScript != stop || got.DeploymentScript != cfg.DeploymentScript ||
			!slices.Equal(got.Command, cfg.Command) || len(got.PortMappings) != len(cfg.PortMappings) {
			t.Fatalf("部署与更新配置相互覆盖: %+v %v", got, err)
		}
	}
}

func TestDockerUpdateCommandTargetsOnlyPreviousContainer(t *testing.T) {
	const script = `echo "${EDO_CONTAINER_NAME}" "$EDO_APPLICATION_ID" "$EDO_IMAGE" "$EDO_PREVIOUS_IMAGE" "$EDO_DEPLOYMENT_TARGET_ID" "$EDO_DEPLOYMENT_ID"
docker container stop --timeout=20 "${EDO_CONTAINER_NAME}"`
	steps, err := dockerUpdateCommandArguments(script, "new", "service", "target", "release", "app", "original", "old")
	if err != nil || len(steps) != 2 ||
		!slices.Equal(steps[0].arguments, []string{"echo", "service", "app", "new", "old", "target", "release"}) ||
		!slices.Equal(steps[1].arguments, []string{"docker", "stop", "--timeout=20", "original"}) {
		t.Fatalf("未使用不可变旧容器身份绑定更新命令: %v %v", steps, err)
	}
	for _, invalid := range []string{
		`docker run -d ${EDO_IMAGE}`, `docker container run -d ${EDO_IMAGE}`, `docker stop manual`,
		`docker stop other ${EDO_CONTAINER_ID}`, `docker rm -f other`, `docker rm -v ${EDO_CONTAINER_ID}`,
		`docker stop -t bad ${EDO_CONTAINER_ID}`, `docker -H tcp://other stop ${EDO_CONTAINER_ID}`,
		`docker inspect other ${EDO_CONTAINER_NAME}`, `docker exec other true`, `echo "$HOME"`,
	} {
		if _, err := NormalizeContainerConfig(model.DockerContainerConfig{UpdateScript: invalid}); !errors.Is(err, ErrInvalidContainerConfig) {
			t.Errorf("未阻止无效命令 %q: %v", invalid, err)
		}
	}
	if _, err := parseDockerRunTemplate(script); err == nil {
		t.Fatal("部署命令仍须包含 docker run")
	}
}

func TestDockerUpdateCommandFailureStopsDeployment(t *testing.T) {
	for _, tc := range []struct {
		command string
		calls   int
		fail    bool
	}{
		{`docker stop "$EDO_CONTAINER_ID"`, 1, false},
		{`false; echo ok`, 1, true},
		{`false && echo skip; echo ok`, 1, true},
		{`false || echo recovered`, 2, false},
	} {
		parsed, err := parseDockerCommand(tc.command, true)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		err = executeDockerSteps(t.Context(), parsed.steps, func(args []string) error {
			calls++
			if args[0] == "false" {
				return errors.New("执行失败")
			}
			return nil
		})
		if (err != nil) != tc.fail || calls != tc.calls {
			t.Errorf("命令 %q 执行 %d 次，错误 %v", tc.command, calls, err)
		}
	}
}

func replacementFixture() container.InspectResponse {
	return container.InspectResponse{
		ID: "old", Image: "image", Name: "/app",
		Config: &container.Config{Labels: map[string]string{"edo.managed": "true", "edo.deployment.target.id": "target", "edo.deployment.id": "previous"}},
		State:  &container.State{Status: container.StateRunning, Running: true},
	}
}

func TestDockerUpdateStopPolicyAndDelayedExit(t *testing.T) {
	for _, tc := range []struct {
		force   bool
		timeout string
	}{{true, "10"}, {false, "-1"}} {
		t.Run(tc.timeout, func(t *testing.T) {
			var stops, inspections atomic.Int32
			old := replacementFixture()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/old/stop"):
					stops.Add(1)
					if r.URL.Query().Get("t") != tc.timeout {
						t.Errorf("错误的停止参数 %s", r.URL.RawQuery)
					}
					if tc.force {
						<-r.Context().Done()
						return
					}
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/old/json"):
					inspected := old
					if inspections.Add(1) > 1 || !tc.force {
						inspected.State = &container.State{Status: container.StateExited}
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(inspected)
				default:
					t.Errorf("意外操作 %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			api, err := client.New(client.WithHost(server.URL), client.WithAPIVersion("1.55"), client.WithTimeout(350*time.Millisecond))
			if err != nil {
				t.Fatal(err)
			}
			defer api.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := stopContainerForReplacement(ctx, api, old, tc.force, io.Discard); err != nil {
				t.Fatal(err)
			}
			old.State = &container.State{Status: container.StateExited}
			if err := stopContainerForReplacement(ctx, api, old, tc.force, io.Discard); err != nil || stops.Load() != 1 {
				t.Fatalf("不能重复停止旧容器: %v %d", err, stops.Load())
			}
		})
	}
}

func TestDockerUpdateRechecksIdentityBeforeReplacement(t *testing.T) {
	old := replacementFixture()
	for _, change := range []func(*container.InspectResponse){
		func(c *container.InspectResponse) { c.Name = "/other" },
		func(c *container.InspectResponse) { c.ID = "other" },
		func(c *container.InspectResponse) { c.Image = "other" },
		func(c *container.InspectResponse) { delete(c.Config.Labels, "edo.managed") },
		func(c *container.InspectResponse) { c.Config.Labels["edo.deployment.target.id"] = "other" },
		func(c *container.InspectResponse) { c.Config.Labels["edo.deployment.id"] = "other" },
	} {
		got := replacementFixture()
		got.State = &container.State{Status: container.StateExited}
		change(&got)
		err := verifyReplacementStop(t.Context(), old, func(context.Context) (client.ContainerInspectResult, error) {
			return client.ContainerInspectResult{Container: got}, nil
		}, true, 0)
		if !errors.Is(err, ErrContainerOwnershipConflict) {
			t.Fatal("退出后身份变更仍被接管", err)
		}
	}
	const cause = "failed to bind host port for 127.0.0.1:8080"
	if err := classifyContainerStartError(fmt.Errorf("daemon: %s", cause)); !errors.Is(err, ErrContainerPortAllocated) || !strings.Contains(err.Error(), cause) {
		t.Fatal("Docker 原始端口冲突信息丢失", err)
	}
}
