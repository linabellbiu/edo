package dockerengine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/moby/moby/client"
)

func TestContainerPlatformsUseSelectedManifestAndImmutableImageID(t *testing.T) {
	imageID := "sha256:" + strings.Repeat("a", 64)
	wrongID := "sha256:" + strings.Repeat("b", 64)
	var lookups atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.55")
		case strings.HasSuffix(r.URL.Path, "/version"):
			_ = json.NewEncoder(w).Encode(map[string]string{"Arch": "aarch64"})
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "native", "ImageManifestDescriptor": map[string]any{"platform": map[string]string{"architecture": "arm64"}}},
				{"Id": "first", "Image": "app:latest", "ImageID": imageID},
				{"Id": "second", "Image": "app:latest", "ImageID": imageID},
				{"Id": "unknown", "Image": "app:latest"},
				{"Id": "changed", "ImageID": wrongID},
			})
		case strings.HasSuffix(r.URL.Path, "/images/"+imageID+"/json"):
			lookups.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": imageID, "Architecture": "x86_64"})
		case strings.HasSuffix(r.URL.Path, "/images/"+wrongID+"/json"):
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": imageID, "Architecture": "arm64"})
		default:
			t.Errorf("不得按标签或容器名猜测架构: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	api, err := client.NewClientWithOpts(client.WithHost(server.URL), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	var previous []Container
	for range 2 {
		items, err := listContainers(t.Context(), api, true)
		if err != nil || len(items) != 5 {
			t.Fatalf("容器列表错误: %v %#v", err, items)
		}
		collectContainerPlatforms(t.Context(), api, "endpoint", items, previous)
		for i, expected := range []string{"arm64", "amd64", "amd64", "", ""} {
			if string(items[i].ImageArchitecture) != expected || items[i].HostArchitecture != "arm64" {
				t.Errorf("容器 %d 混淆了镜像与主机架构: %+v", i, items[i])
			}
		}
		previous = items
	}
	if lookups.Load() != 1 {
		t.Fatalf("同一镜像的多副本或后续快照重复读取 %d 次", lookups.Load())
	}
}
