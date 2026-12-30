package kube

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"edo/internal/model"
)

func inventorySelector(t *testing.T, cluster string, namespaces []string, resources map[string][]string) string {
	t.Helper()
	payload, err := json.Marshal(inventoryWindow{Cluster: cluster, Namespaces: namespaces, Resources: resources})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

func TestInventoryWatchPageAndRevocation(t *testing.T) {
	f := newRBACFixture(t)
	s := f.service
	s.ConfigureInventoryMonitoring()
	w := s.NewInventoryWatch()
	defer w.Replace(nil)
	def, _ := ResourceType("pods")
	key := inventoryKey(f.cluster.ID, clusterQueryVersion(f.cluster), def, "")
	rows := make([]string, 100)
	versions := make([]int, len(rows))
	for i := range rows {
		rows[i] = fmt.Sprintf("pod-%02d", i)
	}
	update := func(index int, ns string) {
		t.Helper()
		versions[index]++
		collection := &inventoryCollection{signatures: map[string][32]byte{}, at: time.Now()}
		for i, name := range rows {
			object := &unstructured.Unstructured{Object: map[string]any{"kind": "Pod", "metadata": map[string]any{"namespace": ns, "name": name, "uid": name, "resourceVersion": fmt.Sprint(versions[i])}}}
			if err := collection.add(def, object); err != nil {
				t.Fatal(err)
			}
		}
		s.inventory.store(key, def, collection, nil)
	}
	page := func(start int) string {
		var names []string
		for _, name := range rows[start : start+10] {
			names = append(names, "team/"+name)
		}
		return inventorySelector(t, key.cluster, []string{"team"}, map[string][]string{"pods": names})
	}
	first, second := page(0), page(10)
	allowed := map[string]bool{"kubernetes.workload.read": true}
	update(0, "team")
	w.Replace(map[string]bool{first: true})
	update(22, "team")
	if len(w.pending) != 0 || len(w.signal) > 0 {
		t.Fatal("同集群页外更新不应触发授权查询或推送")
	}
	update(2, "team")
	if len(w.signal) != 1 {
		t.Fatal("未收到页内变化")
	}
	<-w.Changed()
	w.Replace(map[string]bool{second: true})
	if len(w.pending) != 0 {
		t.Fatal("切页后仍保留旧页待发送通知")
	}
	update(11, "team")
	update(15, "team")
	if len(w.signal) != 1 {
		t.Fatal("同批事件未合并")
	}
	<-w.Changed()
	got := w.Take(f.userCtx, f.userCtx, allowed)
	if len(got) != 1 || !slices.Equal(got[second], []string{"pods"}) {
		t.Fatalf("没有按当前选择器合并事件 %+v", got)
	}
	update(14, "team")
	if err := s.db.Where("role_id = ? AND permission = ?", f.roleID, "kubernetes.workload.read").Delete(&model.RolePermission{}).Error; err != nil {
		t.Fatal(err)
	}
	if len(w.Take(f.userCtx, f.userCtx, allowed)) != 0 {
		t.Fatal("权限撤销后仍发送待推送事件")
	}
	rows = rows[:99]
	update(0, "team")
	if len(w.pending) == 0 {
		t.Fatal("删除页外对象也需要更新目录总数")
	}
	w.Replace(nil)
	if len(s.inventory.windows) > 0 || len(w.pending) > 0 {
		t.Fatal("离开后未释放集群索引和待发事件")
	}
}

func TestInventoryWatchLimitsNamespacesAndDirectoryChanges(t *testing.T) {
	s := &Service{}
	s.ConfigureInventoryMonitoring()
	w := s.NewInventoryWatch()
	defer w.Replace(nil)
	id := uuid.NewString()
	ns := make([]string, 40)
	for i := range ns {
		ns[i] = fmt.Sprintf("team-%02d", i)
	}
	selection := inventorySelector(t, id, ns, map[string][]string{"pods": {"team-39/api"}, "namespaces": {}})
	w.Replace(map[string]bool{selection: true})
	if len(w.windows) != 1 {
		t.Fatal("多选命名空间不能扩大为全部或丢失范围")
	}
	pods, _ := ResourceType("pods")
	key := inventoryKey(id, [32]byte{}, pods, "")
	podIn := func(ns string) *inventoryCollection {
		return &inventoryCollection{items: []unstructured.Unstructured{{Object: map[string]any{"metadata": map[string]any{"name": "api", "namespace": ns}}}}}
	}
	s.inventory.notifyWindows(key, pods, &inventoryCollection{}, podIn("other"), map[string]bool{"other": true}, false)
	if len(w.pending) > 0 {
		t.Fatal("收到了不在选择范围内的命名空间")
	}
	s.inventory.notifyWindows(key, pods, &inventoryCollection{}, podIn("team-39"), map[string]bool{"team-39": true}, false)
	if len(w.pending) != 1 {
		t.Fatal("第 40 个命名空间也必须按选中范围同步")
	}
	clear(w.pending)
	def, _ := ResourceType("namespaces")
	before := &inventoryCollection{items: []unstructured.Unstructured{{Object: map[string]any{"metadata": map[string]any{"name": "team-03", "resourceVersion": "1"}}}}}
	after := &inventoryCollection{items: []unstructured.Unstructured{{Object: map[string]any{"metadata": map[string]any{"name": "team-03", "resourceVersion": "2"}}}}}
	key = inventoryKey(id, [32]byte{}, def, "")
	s.inventory.notifyWindows(key, def, before, after, map[string]bool{"team-03": true}, false)
	if len(w.pending) != 0 {
		t.Fatal("仅订阅目录时不得推送普通修改")
	}
	s.inventory.notifyWindows(key, def, before, &inventoryCollection{}, map[string]bool{"team-03": true}, false)
	if len(w.pending) != 1 {
		t.Fatal("未收到目录变化")
	}
	for hit := range w.pending {
		if hit.namespace != "team-03" {
			t.Fatal("目录变化必须保留命名空间供权限校验")
		}
	}
	invalid := inventorySelector(t, id, []string{"team-03"}, map[string][]string{"pods": {"other/name"}})
	all := inventorySelector(t, id, []string{"*"}, map[string][]string{"pods": nil})
	w.Replace(map[string]bool{invalid: true, all: true, "*": true})
	if len(s.inventory.windows) != 0 {
		t.Fatal("错误范围不能变成全量订阅")
	}
}

func TestInventorySummaryIgnoresSamplingAndUnrelatedChanges(t *testing.T) {
	id := uuid.NewString()
	s := &Service{}
	s.ConfigureInventoryMonitoring()
	w := s.NewInventoryWatch()
	defer w.Replace(nil)
	selection := inventorySelector(t, id, []string{"*"}, map[string][]string{"pods": {}, "nodes": {}})
	overview := selection[:len(selection)-1] + `,"view":"overview"}`
	topology := selection[:len(selection)-1] + `,"view":"topology"}`
	w.Replace(map[string]bool{overview: true, topology: true})
	if len(w.windows) != 2 {
		t.Fatal("统计和拓扑应分别登记")
	}
	notify := func(def ResourceDefinition, a, b *unstructured.Unstructured) []string {
		t.Helper()
		before := &inventoryCollection{items: []unstructured.Unstructured{*a}}
		after := &inventoryCollection{items: []unstructured.Unstructured{*b}}
		s.inventory.notifyWindows(inventoryKey(id, [32]byte{}, def, ""), def, before, after, map[string]bool{a.GetNamespace(): true}, false)
		var views []string
		for hit := range w.pending {
			views = append(views, hit.window.View)
		}
		clear(w.pending)
		slices.Sort(views)
		return views
	}
	pods, _ := ResourceType("pods")
	pod := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "api", "namespace": "team", "resourceVersion": "1"},
		"spec":     map[string]any{"nodeName": "worker-a"},
		"status":   map[string]any{"phase": "Running"},
	}}
	next := pod.DeepCopy()
	next.SetResourceVersion("2")
	if got := notify(pods, pod, next); len(got) != 0 {
		t.Fatalf("版本变化不影响统计: %v", got)
	}
	next.Object["status"] = map[string]any{"phase": "Failed"}
	if got := notify(pods, pod, next); !slices.Equal(got, []string{"overview"}) {
		t.Fatalf("阶段仅影响概览: %v", got)
	}
	next = pod.DeepCopy()
	next.Object["spec"] = map[string]any{"nodeName": "worker-b"}
	if got := notify(pods, pod, next); !slices.Equal(got, []string{"topology"}) {
		t.Fatalf("节点分配仅影响拓扑: %v", got)
	}
	metric := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "worker-a"}, "timestamp": "before", "usage": map[string]any{"cpu": "1"},
	}}
	sample := metric.DeepCopy()
	sample.Object["timestamp"] = "after"
	if got := notify(inventoryMetricDefinition("nodes"), metric, sample); len(got) != 0 {
		t.Fatalf("仅采样时间变化不应刷新: %v", got)
	}
	sample.Object["usage"] = map[string]any{"cpu": "2"}
	if got := notify(inventoryMetricDefinition("nodes"), metric, sample); !slices.Equal(got, []string{"overview", "topology"}) {
		t.Fatalf("实际用量变更必须刷新: %v", got)
	}
}
