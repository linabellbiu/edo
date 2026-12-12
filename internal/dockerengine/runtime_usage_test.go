package dockerengine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
)

func TestContainerUsage(t *testing.T) {
	now := time.Now().UTC()
	stats := container.StatsResponse{
		ID: "current", Read: now, PreRead: now.Add(-time.Second),
		CPUStats:    container.CPUStats{CPUUsage: container.CPUUsage{TotalUsage: 1100}, SystemUsage: 10000, OnlineCPUs: 4},
		PreCPUStats: container.CPUStats{CPUUsage: container.CPUUsage{TotalUsage: 100}, SystemUsage: 8000},
		MemoryStats: container.MemoryStats{Usage: 1024, Stats: map[string]uint64{"total_inactive_file": 256, "inactive_file": 128}},
	}
	point, err := containerUsage("current", stats)
	if err != nil || point.At != now || point.MemoryBytes != 768 || point.CPUMillicores != 2000 {
		t.Fatalf("多核用量或 cgroup v1 文件缓存计算错误: %+v %v", point, err)
	}
	delete(stats.MemoryStats.Stats, "total_inactive_file")
	stats.CPUStats.OnlineCPUs = 0
	stats.CPUStats.CPUUsage.PercpuUsage = []uint64{1, 2}
	stats.CPUStats.CPUUsage.TotalUsage = 100
	point, err = containerUsage("current", stats)
	if err != nil || point.MemoryBytes != 896 || point.CPUMillicores != 0 {
		t.Fatalf("空闲容器或 cgroup v2 文件缓存计算错误: %+v %v", point, err)
	}
	for _, change := range []func(*container.StatsResponse){
		func(r *container.StatsResponse) { r.ID = "other" },
		func(r *container.StatsResponse) { r.PreRead = time.Time{} },
		func(r *container.StatsResponse) { r.CPUStats.CPUUsage.TotalUsage = 99 },
		func(r *container.StatsResponse) { r.CPUStats.SystemUsage = r.PreCPUStats.SystemUsage },
		func(r *container.StatsResponse) { r.MemoryStats = container.MemoryStats{} },
	} {
		invalid := stats
		change(&invalid)
		if _, err := containerUsage("current", invalid); err == nil {
			t.Fatal("容器身份变化、重置计数器或缺失样本不能计为空闲")
		}
	}
}

func TestUsageRequiresCurrentDeploymentIdentity(t *testing.T) {
	id := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.54")
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]map[string]string{{"Id": id}})
		case strings.HasSuffix(r.URL.Path, "/json"):
			labels := map[string]string{"edo.managed": "true", "edo.deployment.target.id": "target", "edo.deployment.id": "release"}
			if strings.HasSuffix(r.URL.Path, "/"+id+"/json") {
				labels = map[string]string{"com.docker.compose.project": composeProjectName("target"), "com.docker.compose.service": "app", composeReleaseLabel: "release"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Name": "/app", "Config": map[string]any{"Labels": labels}, "State": map[string]any{"Status": "running", "Running": true}})
		default:
			t.Errorf("状态检查不应访问其他 Docker 接口: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s, db := newMonitorTestService(t)
	endpoint := createMonitorEndpoint(t, db, "usage-endpoint", strings.Replace(server.URL, "http://", "tcp://", 1), "")
	check := func(state RuntimeState, err error) {
		t.Helper()
		if err != nil || !slices.Equal(state.UsageContainerIDs("target", "release"), []string{id}) ||
			len(state.UsageContainerIDs("target", "previous")) != 0 || len(state.UsageContainerIDs("other", "release")) != 0 {
			t.Fatalf("未绑定准确实例和发布身份: %+v %v", state, err)
		}
	}
	check(s.ContainerRuntimeState(context.Background(), endpoint.ID, "app"))
	check(s.ComposeRuntimeState(context.Background(), endpoint.ID, "target", "app"))
}
