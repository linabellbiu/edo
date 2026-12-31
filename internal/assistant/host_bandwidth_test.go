package assistant

import (
	"slices"
	"testing"
)

func TestHostBandwidthGuide(t *testing.T) {
	for _, query := range []string{
		"如何给主服务器预留共享带宽，设置动态限速", "带宽管理 单机限速 带宽拓扑",
		"创建带宽后批量关联主机并调整配额", "共享带宽不限速 多台优先主机",
		"共享带宽在哪里添加主机，需要先停用限速吗", "怎么从带宽拓扑移除主机",
		"选择手动限速后怎么添加主机", "动态限速还没保存，可以添加主机吗",
		"批量移除主机会自动重新分配带宽吗", "移除优先主机后还会采样吗",
		"共享带宽 20 Mbps，四台单机上限合计 31 Mbps 可以吗", "手动限速填 0 是什么意思",
		"怎么给每台普通主机设置不同的最低带宽", "动态限速的最低带宽能填 0.125 Mbps 吗",
	} {
		checkBandwidthGuide(t, query)
	}
	steps := manuals.details["host_bandwidth"].Steps
	add := slices.IndexFunc(steps, func(step GuideStep) bool { return step.Target == "host-bandwidth-add" })
	if add < 0 || add+2 >= len(steps) || steps[add+1].Target != "host-bandwidth-hosts" || steps[add+2].Target != "host-bandwidth-assign" {
		t.Fatalf("带宽引导应先打开添加主机，再选择和确认，当前步骤 %v", steps)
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
		t.Fatalf("查询 %q 未命中主机带宽操作手册", query)
	}
}
