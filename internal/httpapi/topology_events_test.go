package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"edo/internal/access"
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/projectresource"

	"gorm.io/gorm"
)

func TestStateWebSocketTopologySubscription(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, pool *gorm.DB) {
		value.ProjectResources = projectresource.New(pool, value.Access, value.Logger)
		deps = *value
		db = pool
	})
	defer cleanup()
	user, err := deps.Accounts.CreateUser(t.Context(), "node-events", "节点查看者", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	grantProjectMembershipForTest(t, deps, user)
	if err := deps.Access.SetUserPermissions(t.Context(), user.ID, access.UserPermissionOverrides{Allow: []string{"kubernetes.node.read", "cluster.read"}}); err != nil {
		t.Fatal(err)
	}
	project := database.GlobalDefaultProjectID()
	for _, id := range []string{"a", "b", "c", "d", "other", "outside", "private", "limited", "excluded"} {
		dept := user.DepartmentID
		if id == "outside" {
			dept = "another-dept"
		}
		cluster := &model.KubernetesCluster{ID: id, DepartmentID: dept, ProjectID: project, Name: "集群-" + id, Mode: model.KubernetesKubeconfig, IsActive: true}
		if err := db.Create(cluster).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&model.KubernetesRBACPolicy{ID: "policy", ClusterID: "limited", DepartmentID: user.DepartmentID, ProjectID: project, Enabled: true, DesiredEnabled: true, Status: "synced"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ProjectResourceExclusion{ID: "excluded", ProjectID: project, ResourceKind: "cluster", ResourceID: "excluded", IsRemoved: true, CreatedBy: user.ID}).Error; err != nil {
		t.Fatal(err)
	}
	login := performJSONRequest(t, router, http.MethodPost, "/api/v1/auth/login", map[string]string{"username": user.Username, "password": "correct horse battery staple"}, nil)
	server := httptest.NewServer(router)
	defer server.Close()
	conn := dialRealtime(t, server.URL, "/api/v1/events/ws", stateSubprotocol, login.Result().Cookies()[0])
	defer conn.Close()
	read := func(kind string) stateEvent {
		t.Helper()
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var event stateEvent
		if err := conn.ReadJSON(&event); err != nil || event.Type != kind {
			t.Fatalf("期望 %s，实际 %+v，读取错误 %v", kind, event, err)
		}
		return event
	}
	read("resync")
	subscribe := func(revision uint64, ids ...string) {
		t.Helper()
		if err := conn.WriteJSON(stateSubscription{Type: "subscribe", Revision: revision, Scope: map[string][]string{"cluster_topology": ids, "clusters": {"a"}}}); err != nil {
			t.Fatal(err)
		}
		ack := read("subscribed")
		if ack.Revision != revision || len(ack.Changes) != 0 || len(ack.Resources) != 0 {
			t.Fatalf("订阅只应确认版本号: %+v", ack)
		}
	}
	assertIDs := func(want ...string) {
		t.Helper()
		event := read("changed")
		var ids []string
		for _, change := range event.Changes {
			if change.Resource != "cluster_topology" || change.ApplicationID != "" || change.WorkflowID != "" {
				t.Fatalf("节点通知只应携带集群标识: %+v", change)
			}
			ids = append(ids, change.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(event.Resources, []string{"cluster_topology"}) || !slices.Equal(ids, want) {
			t.Fatalf("期望 %v，实际 %+v", want, event)
		}
	}
	subscribe(1, "a", "b", "c", "d", "d", "outside", "limited", "private", "excluded")
	for _, id := range []string{"a", "b", "c", "d", "d", "other", "outside", "limited", "excluded"} {
		deps.Realtime.Changed(t.Context(), "cluster_topology", id)
	}
	other := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: user.DepartmentID, UserID: "other"})
	deps.Realtime.Changed(other, "cluster_topology", "private")
	assertIDs("a", "b", "c", "d")
	subscribe(2, "d", "private")
	personal := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: user.DepartmentID, UserID: user.ID})
	deps.Realtime.Changed(t.Context(), "cluster_topology", "a")
	deps.Realtime.Changed(personal, "cluster_topology", "private")
	assertIDs("private")
	subscribe(3)
	deps.Realtime.Changed(t.Context(), "cluster_topology", "d")
	deps.Realtime.Changed(t.Context(), "clusters", "a")
	if event := read("changed"); !slices.Equal(event.Resources, []string{"clusters"}) {
		t.Fatalf("清空订阅后不应再收到角色变化: %+v", event)
	}
	subscribe(4, "a")
	if err := deps.Access.SetUserPermissions(t.Context(), user.ID, access.UserPermissionOverrides{Allow: []string{"cluster.read"}, Deny: []string{"kubernetes.node.read"}}); err != nil {
		t.Fatal(err)
	}
	deps.Realtime.Changed(t.Context(), "cluster_topology", "a")
	deps.Realtime.Changed(t.Context(), "clusters", "a")
	if event := read("changed"); !slices.Equal(event.Resources, []string{"clusters"}) {
		t.Fatalf("撤销节点权限后不应再收到角色变化: %+v", event)
	}
}

func TestStateWebSocketOnlyVisibleClusters(t *testing.T) {
	var deps Dependencies
	var db *gorm.DB
	router, cleanup := newAuthTestRouter(t, func(value *Dependencies, pool *gorm.DB) { deps = *value; db = pool })
	defer cleanup()
	server := httptest.NewServer(router)
	defer server.Close()
	clusters := make([]model.KubernetesCluster, 100)
	ids := make([]string, len(clusters))
	for i := range clusters {
		ids[i] = fmt.Sprintf("page-cluster-%02d", i)
		clusters[i] = model.KubernetesCluster{ID: ids[i], Name: ids[i], DepartmentID: database.DefaultDepartmentID, ProjectID: database.GlobalDefaultProjectID(), Mode: model.KubernetesKubeconfig, IsActive: true}
	}
	if err := db.Create(&clusters).Error; err != nil {
		t.Fatal(err)
	}
	conn := dialRealtime(t, server.URL, "/api/v1/events/ws", stateSubprotocol, realtimeLogin(t, router))
	if err := conn.SetReadDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var hello stateEvent
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != "resync" {
		t.Fatal("握手失败", err)
	}
	for page := range 2 {
		visible := ids[page*10 : page*10+10]
		subscribeTestScope(t, conn, uint64(page+1), map[string][]string{"clusters": visible})
		for _, index := range []int{0, 9, 10, 19, 99} {
			deps.Realtime.Changed(t.Context(), "clusters", ids[index])
		}
		var event stateEvent
		if err := conn.ReadJSON(&event); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range event.Changes {
			got = append(got, item.ID)
		}
		slices.Sort(got)
		if event.Type != "changed" || !slices.Equal(event.Resources, []string{"clusters"}) || !slices.Equal(got, []string{visible[0], visible[9]}) {
			t.Fatalf("第%d页收到了错误范围 %+v", page+1, event)
		}
	}
	subscribeTestScope(t, conn, 3, map[string][]string{"clusters": {}})
	deps.Realtime.Changed(t.Context(), "clusters", ids[11])
	deps.Realtime.Changed(t.Context(), "cluster_list", database.DefaultDepartmentID)
	var structural stateEvent
	if err := conn.ReadJSON(&structural); err != nil || !slices.Equal(structural.Resources, []string{"clusters"}) || len(structural.Changes) > 0 {
		t.Fatalf("空页只应收到目录变化 %+v %v", structural, err)
	}
	subscribeTestScope(t, conn, 4, map[string][]string{"clusters": {"*"}})
	deps.Realtime.Changed(t.Context(), "clusters", ids[99])
	var overview stateEvent
	if err := conn.ReadJSON(&overview); err != nil || !slices.Equal(overview.Resources, []string{"clusters"}) || len(overview.Changes) != 0 {
		t.Fatalf("概览无需接收集群标识 %+v %v", overview, err)
	}
}
