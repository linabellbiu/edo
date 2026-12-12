package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/cache"
	"edo/internal/config"
	"edo/internal/deployment"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

func TestDeploymentRuntimeUsageWindowsHTTP(t *testing.T) {
	const path = "/api/v1/deployments/usage-deployment/runtime"
	id := strings.Repeat("a", 64)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.54")
		case strings.HasSuffix(r.URL.Path, "/json"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": id, "Name": "/usage-container",
				"Config": map[string]any{"Labels": map[string]string{
					"edo.managed": "true", "edo.deployment.id": "usage-deployment", "edo.deployment.target.id": "usage-target",
				}},
				"State": map[string]any{"Status": "running", "Running": true},
			})
		case strings.HasSuffix(r.URL.Path, "/stats"):
			at := time.Now().UTC()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": id, "read": at, "preread": at.Add(-time.Second),
				"cpu_stats":    map[string]any{"cpu_usage": map[string]uint64{"total_usage": 2}, "online_cpus": 1, "system_cpu_usage": 100},
				"precpu_stats": map[string]any{"cpu_usage": map[string]uint64{"total_usage": 1}, "system_cpu_usage": 50},
				"memory_stats": map[string]uint64{"usage": 4096},
			})
		default:
			t.Errorf("意外的 Docker 请求: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var service *deployment.Service
	router, closeTest := newAuthTestRouter(t, func(deps *Dependencies, db *gorm.DB) {
		var admin model.User
		if err := db.Select("uuid").First(&admin, "username = ?", "admin").Error; err != nil {
			t.Fatal(err)
		}
		endpoint := model.DockerEndpoint{ID: "usage-endpoint", HostID: "httpapi-deployment-host", Host: server.URL, Name: "usage", IsActive: true}
		record := model.DeploymentRecord{
			ID: "usage-deployment", TargetID: "usage-target", HostID: endpoint.HostID, RuntimeID: endpoint.ID,
			RequestedBy: admin.ID, WorkloadName: "usage-container", ApplicationID: "usage-app", PipelineRunID: "usage-run",
			Platform: model.DeploymentDocker, DeploymentPlanID: "usage-plan", DeploymentPlanKind: model.DeploymentPlanDocker, Status: model.DeploymentSucceeded,
		}
		for _, item := range []any{&endpoint, &model.HostCapability{HostID: endpoint.HostID, Kind: model.HostCapabilityDocker, RuntimeID: endpoint.ID, Status: model.HostCapabilityReady}, &record} {
			if err := db.Create(item).Error; err != nil {
				t.Fatal(err)
			}
		}
		docker := dockerengine.NewService(db, nil, config.Runtime{ConnectTimeout: time.Second, RequestTimeout: time.Second})
		service = deployment.NewService(db, docker, nil, nil, nil, "", deps.Logger)
		deps.Deployments = service
	})
	defer closeTest()
	cookie := loginForDepartmentTest(t, router, "admin")
	for _, query := range []string{"", "6", "05", "-5", "5&usage_minutes=60", "private-input", "999999999999999999999"} {
		response := performJSONRequest(t, router, http.MethodGet, path+"?usage_minutes="+query, nil, cookie)
		var payload errorResponse
		if response.Code != http.StatusBadRequest || json.Unmarshal(response.Body.Bytes(), &payload) != nil ||
			payload.Code != "invalid_usage_minutes" || payload.Message != deployment.ErrRuntimeUsageMinutes.Error() {
			t.Fatalf("无效区间应返回安全的中文提示: %d %s", response.Code, response.Body.String())
		}
	}
	read := func(query string) *deployment.RuntimeUsage {
		t.Helper()
		response := performJSONRequest(t, router, http.MethodGet, path+query, nil, cookie)
		var payload struct {
			Runtime deployment.RuntimeState `json:"runtime"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil {
			t.Fatalf("用量查询失败: %d %s", response.Code, response.Body.String())
		}
		return payload.Runtime.Usage
	}
	if read("?usage_minutes=60") != nil || calls.Load() != 0 {
		t.Fatal("首次打开历史图表不应主动访问主机")
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- service.RunRuntimeSnapshotSync(ctx) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if usage := read(""); usage != nil && usage.State == cache.SnapshotOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待后台真实采样路径超时")
		}
		time.Sleep(20 * time.Millisecond)
	}
	count := calls.Load()
	for query, minutes := range map[string]time.Duration{"": 15, "?usage_minutes=5": 5, "?usage_minutes=15": 15, "?usage_minutes=30": 30, "?usage_minutes=60": 60} {
		before := time.Now()
		usage := read(query)
		if usage == nil || usage.To.Sub(usage.From) != minutes*time.Minute || usage.To.Before(before) || usage.To.After(time.Now()) ||
			len(usage.Samples) != 1 || usage.Samples[0].MemoryBytes != 4096 || usage.Samples[0].CPUMillicores != 20 {
			t.Fatalf("时间范围或缓存样本不正确: %s %+v", query, usage)
		}
	}
	if calls.Load() != count {
		t.Fatal("切换时间范围触发了额外的 Docker 请求")
	}
}
