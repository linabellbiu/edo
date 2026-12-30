package buildagent

import (
	"fmt"
	"testing"
	"time"
)

func TestWatchPageIgnoresOtherProjectAndOffPageExpirations(t *testing.T) {
	now := time.Now()
	hub := &Hub{cfg: settings{Timing: DefaultTiming()}, runtime: map[string]*machine{}, now: func() time.Time { return now }}
	for i := range 100 {
		id := fmt.Sprintf("agent-%02d", i)
		hub.cfg.Nodes = append(hub.cfg.Nodes, registration{Project: "b", Node: Node{ID: "hidden-" + id}}, registration{Project: "a", Node: Node{ID: id, Enabled: true}})
		hub.runtime[id] = &machine{}
	}
	hub.runtime["agent-00"].last = now.Add(-9 * time.Second)
	hub.runtime["agent-14"].last = now.Add(-2 * time.Second)
	page, _, deadline := hub.WatchPage("a", 10, 10)
	if page.Total != 100 || len(page.Nodes) != 10 || page.Nodes[0].ID != "agent-10" || page.Nodes[9].ID != "agent-19" || deadline != 8*time.Second {
		t.Fatalf("分页范围或离线计时错误，合计 %d，本页 %d，剩余 %s", page.Total, len(page.Nodes), deadline)
	}
	now = now.Add(9 * time.Second)
	page, _, deadline = hub.WatchPage("a", 10, 10)
	if page.Nodes[4].Online || deadline != 0 {
		t.Fatal("本页最后一个在线节点离线后应停止计时")
	}
	if last := hub.ViewPage("a", 100, 10); last.Total != 100 || len(last.Nodes) != 0 {
		t.Fatal("越界页不应退回全量数据")
	}
}
