package deployment

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
)

func TestCrossDepartmentDockerTargetKeepsApplicationScope(t *testing.T) {
	s, db, runtimeID := newDeploymentTestService(t)
	var contacts atomic.Int32
	// 只观察是否到达试验端点，拒绝真正拉取镜像或创建容器。
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacts.Add(1)
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.54")
			return
		}
		http.Error(w, "测试端点不执行部署", http.StatusForbidden)
	}))
	t.Cleanup(engine.Close)
	if err := db.Model(&model.Host{}).Where("uuid = ?", dockerTestHostID).
		Updates(map[string]any{"project_id": "host-project", "department_id": "host-department"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", runtimeID).
		Updates(map[string]any{"project_id": "host-project", "department_id": "host-department", "host": engine.URL}).Error; err != nil {
		t.Fatal(err)
	}
	user := model.User{ID: "deployment-admin", Username: "deployment-admin", IsSuperuser: true, IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	worker := deploymentExecutionTestContext()
	scope, _ := database.DepartmentScopeFromContext(worker)
	scope.UserID = user.ID
	admin := database.WithDepartmentScope(worker, scope)
	input := TargetInput{Name: "未分组目标", Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: runtimeID, WorkloadName: "test-app"}
	target, err := s.CreateTarget(admin, user.ID, input)
	if err != nil || target.ProjectID != scope.ProjectID || target.DepartmentID != scope.DepartmentID || target.HostID != dockerTestHostID {
		t.Fatalf("跨部门保存目标未保留应用及主机身份: %v", err)
	}
	scope.UserID = "operator"
	member := database.WithDepartmentScope(worker, scope)
	if _, err := s.CreateTarget(member, scope.UserID, input); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("普通成员选择了跨部门主机: %v", err)
	}
	record, err := s.Request(admin, user.ID, RequestInput{TargetID: target.ID, Image: "registry.example.com/team/app@sha256:" + strings.Repeat("f", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(worker, record.ID); err == nil || contacts.Load() == 0 {
		t.Fatalf("队列未按当前授权访问指定测试端点: %v", err)
	}
	background := s.runtimeCollectionContext(worker, record)
	observed, err := s.runtimeSnapshotKey(background, record)
	if err != nil || observed == "" {
		t.Fatalf("后台未按真实主机和应用归属计算实例缓存身份: %v", err)
	}
	if key, err := s.runtimeSnapshotKey(admin, record); err != nil || key != observed {
		t.Fatalf("管理员读取与后台采集的实例身份不一致: %v", err)
	}
	if _, err := s.runtimeSnapshotKey(s.runtimeCollectionContext(member, record), record); err == nil {
		t.Fatal("普通成员借用了发布人的跨部门快照")
	}
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", runtimeID).Update("host_id", "different-host").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.runtimeSnapshotKey(admin, record); err == nil {
		t.Fatal("重新关联的端点仍能读取原主机快照")
	}
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", runtimeID).Update("host_id", target.HostID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&user).Update("is_superuser", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.runtimeSnapshotKey(background, record); err == nil {
		t.Fatal("管理员降权后仍可跨部门读取快照")
	}
}

func TestPinnedHostDoesNotRequireEnvironment(t *testing.T) {
	s, db, runtimeID := newDeploymentTestService(t)
	group := model.Environment{ID: "inactive-legacy-group", Name: "旧主机组", IsActive: true, ProjectID: "original-project", DepartmentID: database.DefaultDepartmentID}
	if err := db.Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&group).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{UserID: "admin", DepartmentID: database.DefaultDepartmentID, ProjectID: "another-project"})
	for _, groupID := range []string{"", group.ID, "missing-group"} {
		input := TargetInput{Name: "固定主机-" + groupID, Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: runtimeID, EnvironmentID: groupID}
		target, err := s.CreateTarget(ctx, "admin", input)
		if err != nil || target.HostID != dockerTestHostID || target.RuntimeID != runtimeID {
			t.Fatalf("固定主机被旧分组阻断或被替换: target=%+v err=%v", target, err)
		}
	}
	foreign := database.WithDepartmentScope(ctx, database.DepartmentScope{UserID: "operator", ProjectID: "another-project", DepartmentID: "other-department"})
	input := TargetInput{Name: "跨部门主机", Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: runtimeID}
	if _, err := s.CreateTarget(foreign, "operator", input); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("跨部门主机不应成为执行目标: %v", err)
	}
	if err := db.Model(&model.Host{}).Where("uuid = ?", dockerTestHostID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTarget(ctx, "admin", input); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("停用主机不应成为执行目标: %v", err)
	}
}
