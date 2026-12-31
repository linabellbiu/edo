package assistant

import "testing"

func TestHostBandwidthGuide(t *testing.T) {
	for _, query := range []string{"如何给主服务器预留共享带宽，设置动态限速", "带宽管理 单机限速 带宽拓扑"} {
		checkBandwidthGuide(t, query)
	}
}

func checkBandwidthGuide(t *testing.T, query string) {
	t.Helper()
	result, err := (&assistantTool{}).knowledge(t.Context(), toolInput{Resource: "manual", Query: query})
	if err != nil {
		t.Fatal(err)
	}
	entries := result.(map[string]any)["entries"].([]knowledgeEntry)
	if len(entries) == 0 || entries[0].ID != "host_bandwidth" || entries[0].Path != "/hosts" {
		t.Fatal("未命中主机动态限速操作手册")
	}
}
