package dockerengine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUsageGenerationDockerInspect(t *testing.T) {
	id := strings.Repeat("a", 64)
	const started = "2026-12-01T01:02:03.123456789Z"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.54")
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/containers/app/json") {
			t.Errorf("不应额外请求其他接口: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": id, "Name": "/app", "RestartCount": 3,
			"Config": map[string]any{"Labels": map[string]string{"edo.managed": "true", "edo.deployment.target.id": "target", "edo.deployment.id": "release"}},
			"State":  map[string]any{"Running": true, "StartedAt": started, "Status": "running"},
		})
	}))
	defer server.Close()
	s, db := newMonitorTestService(t)
	endpoint := createMonitorEndpoint(t, db, "usage-generation", strings.Replace(server.URL, "http://", "tcp://", 1), "")
	state, err := s.ContainerRuntimeState(t.Context(), endpoint.ID, "app")
	if err != nil || len(state.UsageContainerIDs("target", "release")) != 1 || len(state.UsageContainerIDs("target", "other")) != 0 {
		t.Fatalf("没有沿用发布身份校验: %v", err)
	}
	generation := state.UsageGeneration()
	if len(generation) != 64 || state.usageRestartCount != 3 || state.usageStartedAt == nil || state.usageStartedAt.UTC().Format(time.RFC3339Nano) != started {
		t.Fatal("未保留实际启动时间和重启次数")
	}
	encoded, err := json.Marshal(state)
	if err != nil || strings.Contains(string(encoded), generation) || strings.Contains(string(encoded), started) || strings.Contains(strings.ToLower(string(encoded)), "restart") {
		t.Fatal("私有采样身份不应出现在运行状态响应中")
	}
	later := state.usageStartedAt.Add(time.Nanosecond)
	for _, change := range []func(*RuntimeState){
		func(v *RuntimeState) { v.usageStartedAt = &later },
		func(v *RuntimeState) { v.usageRestartCount++ },
		func(v *RuntimeState) { v.ResourceID = strings.Repeat("b", 64) },
	} {
		next := state
		change(&next)
		if next.UsageGeneration() == generation {
			t.Fatal("重启或更换容器不应复用历史")
		}
	}
	state.usageStartedAt = nil
	fallback := state.UsageGeneration()
	state.usageRestartCount++
	if fallback == "" || state.UsageGeneration() == fallback {
		t.Fatal("启动时间缺失时仍须区分实际重启次数")
	}
	state.Running = false
	if state.UsageGeneration() != "" {
		t.Fatal("已停止容器不应产生采样身份")
	}
}

func TestUsageGenerationComposeOrderAndRunningMembership(t *testing.T) {
	start := time.Date(2026, 12, 1, 1, 2, 3, 4, time.UTC)
	sameTime := start.In(time.FixedZone("UTC+8", 8*3600))
	a := ComposeContainerState{ID: strings.Repeat("a", 64), Running: true, StartedAt: &start, RestartCount: 1}
	b := ComposeContainerState{ID: strings.Repeat("b", 64), Running: true}
	stopped := ComposeContainerState{ID: strings.Repeat("c", 64)}
	makeState := func(first, second ComposeContainerState) RuntimeState {
		return RuntimeState{Kind: "compose", RuntimeID: "endpoint", Services: []ComposeServiceState{
			{Containers: []ComposeContainerState{first, stopped}}, {Containers: []ComposeContainerState{second}},
		}}
	}
	original := makeState(a, b).UsageGeneration()
	a.StartedAt = &sameTime
	stopped.RestartCount++
	reordered := makeState(b, a)
	reordered.Services[0].Containers = append(reordered.Services[0].Containers, a)
	if original == "" || reordered.UsageGeneration() != original {
		t.Fatal("同一批运行容器的顺序、时区、重复项及已停止容器不应改变采样身份")
	}
	for _, change := range []func(*ComposeContainerState){
		func(v *ComposeContainerState) { v.Running = false },
		func(v *ComposeContainerState) { v.StartedAt = &start },
		func(v *ComposeContainerState) { v.ID = strings.Repeat("d", 64) },
		func(v *ComposeContainerState) { v.RestartCount++ },
	} {
		next := b
		change(&next)
		if makeState(a, next).UsageGeneration() == original {
			t.Fatal("运行容器或启动次数变化后仍复用原采样身份")
		}
	}
	if makeState(stopped, stopped).UsageGeneration() != "" {
		t.Fatal("全部停止时不应生成采样身份")
	}
}
