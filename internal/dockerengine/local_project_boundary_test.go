package dockerengine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
)

// Docker 连接属于部门级基础设施：同部门的项目共用，跨部门完全不可见。
func TestLocalDockerEndpointRequiresVisibleActiveDepartmentHost(t *testing.T) {
	service, db := newMonitorTestService(t)
	// 无效协议保证红灯阶段也不会接触开发机 Docker。
	service.config.DockerBuilderHost = "boundary-invalid://must-not-connect"
	owner := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
		UserID: "local-owner", DepartmentID: database.DefaultDepartmentID,
		ProjectID: database.DefaultProjectID(database.DefaultDepartmentID),
	})
	foreign := database.WithDepartmentScope(context.Background(), database.DepartmentScope{
		UserID: "foreign-owner", DepartmentID: "another-department", ProjectID: "another-project",
	})
	local, err := service.Find(owner, LocalEndpointID)
	if err != nil || !local.IsActive {
		t.Fatalf("本部门应保留正常的本地目标: %v", err)
	}
	for _, test := range []struct {
		name string
		run  func() error
	}{
		{"查找", func() error { _, err := service.Find(foreign, LocalEndpointID); return err }},
		{"客户端", func() error { _, err := service.Client(foreign, LocalEndpointID); return err }},
		{"长任务客户端", func() error { _, err := service.executionClient(foreign, LocalEndpointID); return err }},
		{"容器列表", func() error { _, err := service.Containers(foreign, LocalEndpointID, true); return err }},
		{"容器列表快照", func() error { _, err := service.ContainerListSnapshot(foreign, LocalEndpointID, true); return err }},
		{"容器日志", func() error {
			_, err := service.ContainerLogs(foreign, LocalEndpointID, strings.Repeat("a", 64), ContainerLogOptions{Tail: 10})
			return err
		}},
		{"监控", func() error { _, err := service.PingForMonitor(foreign, LocalEndpointID); return err }},
		{"终端版本", func() error { _, err := service.TerminalRevision(foreign, LocalEndpointID); return err }},
		{"直接客户端", func() error { _, err := service.clientForEndpoint(foreign, local); return err }},
		{"直接监控版本", func() error { _, err := service.monitorRevision(foreign, local); return err }},
		{"改名", func() error { _, err := service.Rename(foreign, LocalEndpointID, "禁止跨部门改名"); return err }},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.run(); !errors.Is(err, ErrEndpointNotFound) {
				t.Fatalf("其他部门必须在传输或写入之前拒绝: %v", err)
			}
		})
	}
	endpoints, err := service.List(foreign)
	if err != nil || len(endpoints) != 0 {
		t.Fatalf("未授权部门不得看到合成本地目标: count=%d err=%v", len(endpoints), err)
	}
	var localHost model.Host
	if err := db.WithContext(owner).First(&localHost, "uuid = ?", model.BuiltinLocalHostID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.WithContext(owner).Model(&localHost).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.Find(owner, LocalEndpointID); !errors.Is(err, ErrEndpointNotFound) {
		t.Fatalf("停用本地主机后不得再合成可用连接: %v", err)
	}
}

func TestDockerEndpointListFollowsDepartmentScope(t *testing.T) {
	service, db := newMonitorTestService(t)
	ownerProject := database.DefaultProjectID(database.DefaultDepartmentID)
	owner := database.WithDepartmentScope(context.Background(), database.DepartmentScope{DepartmentID: database.DefaultDepartmentID, ProjectID: ownerProject})
	sibling := database.WithDepartmentScope(context.Background(), database.DepartmentScope{DepartmentID: database.DefaultDepartmentID, ProjectID: "sibling-project"})
	outside := database.WithDepartmentScope(context.Background(), database.DepartmentScope{DepartmentID: "another-department", ProjectID: "another-project"})
	endpoint := model.DockerEndpoint{ID: "department-remote-endpoint", Name: "部门远端", Host: "unix:///must-not-connect.sock", IsActive: true}
	if err := db.WithContext(sibling).Create(&endpoint).Error; err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		ctx  context.Context
	}{
		{"创建连接的项目", owner},
		{"同部门的其他项目", sibling},
	} {
		t.Run(test.name, func(t *testing.T) {
			items, err := service.List(test.ctx)
			if err != nil || len(items) != 2 || items[0].ID != LocalEndpointID || items[1].ID != endpoint.ID {
				t.Fatalf("同部门项目应共用真实基础设施: count=%d err=%v", len(items), err)
			}
		})
	}
	if items, err := service.List(outside); err != nil || len(items) != 0 {
		t.Fatalf("其他部门不得看到本部门的连接: count=%d err=%v", len(items), err)
	}
	local, err := service.Find(owner, LocalEndpointID)
	if err != nil || !local.IsActive || local.ProjectID != ownerProject || local.DepartmentID != database.DefaultDepartmentID {
		t.Fatalf("本地目标必须携带真实主机归属: %v", err)
	}
	if _, err := service.Find(outside, endpoint.ID); !errors.Is(err, ErrEndpointNotFound) {
		t.Fatalf("跨部门查询远端连接必须按不存在处理: %v", err)
	}
	if _, err := service.Find(outside, LocalEndpointID); !errors.Is(err, ErrEndpointNotFound) {
		t.Fatalf("跨部门查询本地连接必须按不存在处理: %v", err)
	}
	if _, err := service.Find(sibling, endpoint.ID); err != nil {
		t.Fatalf("同部门的远端连接不能被误伤: %v", err)
	}
}
