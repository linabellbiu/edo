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
	"github.com/google/uuid"
)

func TestAssignedHostRevokedBeforeExecution(t *testing.T) {
	s, db, runtimeID := newDeploymentTestService(t)
	projectID := uuid.NewString()
	configureDeploymentAuthorizationTestActor(t, db, projectID, database.DefaultDepartmentID, "assigned-operator", "deployment.execute")
	worker := deploymentExecutionTestContext(projectID)
	scope, _ := database.DepartmentScopeFromContext(worker)
	scope.UserID = "assigned-operator"
	member := database.WithDepartmentScope(worker, scope)
	owner := model.Department{ID: uuid.NewString(), Name: "主机来源部门", IsActive: true}
	grant := model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: projectID, HostID: dockerTestHostID, SourceDepartmentID: owner.ID, TargetDepartmentID: scope.DepartmentID}
	for _, row := range []any{&owner, &model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: projectID, Revision: 1}, &grant} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	var contacts atomic.Int32
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		contacts.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(engine.Close)
	if err := db.Model(&model.Host{}).Where("uuid = ?", dockerTestHostID).Update("department_id", owner.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", runtimeID).Updates(map[string]any{"department_id": owner.ID, "host": engine.URL}).Error; err != nil {
		t.Fatal(err)
	}
	input := TargetInput{Name: "已添加的主机", Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: runtimeID, WorkloadName: "test-app"}
	target, err := s.CreateTarget(member, scope.UserID, input)
	if err != nil {
		t.Fatal(err)
	}
	request := RequestInput{TargetID: target.ID, Image: "registry.example.com/team/app@sha256:" + strings.Repeat("f", 64)}
	record, err := s.Request(member, scope.UserID, request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.runtimeSnapshotKey(member, record); err != nil {
		t.Fatalf("已分配的主机无法读取本项目实例: %v", err)
	}
	if err := db.Delete(&grant).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.runtimeSnapshotKey(member, record); err == nil {
		t.Fatal("移除主机后仍可读取运行快照")
	}
	if err := s.Run(worker, record.ID); err == nil || contacts.Load() != 0 {
		t.Fatalf("撤销后队列任务仍可访问主机: %v, %d", err, contacts.Load())
	}
}

func TestSameDepartmentDockerTargetKeepsApplicationScope(t *testing.T) {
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
		Update("project_id", "host-project").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", runtimeID).
		Updates(map[string]any{"project_id": "host-project", "host": engine.URL}).Error; err != nil {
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
		t.Fatalf("同部门保存目标未保留应用及主机身份: %v", err)
	}
	scope.UserID = "operator"
	member := database.WithDepartmentScope(worker, scope)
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
		t.Fatal("普通成员借用了发布人的其他项目主机快照")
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
		t.Fatal("管理员降权后仍可读取其他项目主机快照")
	}
}

func TestCrossDepartmentDockerTargetRejectedBeforeExecution(t *testing.T) {
	s, db, runtimeID := newDeploymentTestService(t)
	user := model.User{ID: "deployment-admin", Username: "deployment-admin", IsSuperuser: true, IsActive: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	worker := deploymentExecutionTestContext()
	scope, _ := database.DepartmentScopeFromContext(worker)
	scope.UserID, scope.AllDepartments = user.ID, true
	admin := database.WithDepartmentScope(worker, scope)
	var contacts atomic.Int32
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		contacts.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(engine.Close)
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", runtimeID).Update("host", engine.URL).Error; err != nil {
		t.Fatal(err)
	}
	input := TargetInput{Name: "固定主机", Platform: model.DeploymentDocker, HostID: dockerTestHostID, RuntimeID: runtimeID, WorkloadName: "test-app"}
	target, err := s.CreateTarget(admin, user.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	request := RequestInput{TargetID: target.ID, Image: "registry.example.com/team/app@sha256:" + strings.Repeat("f", 64)}
	record, err := s.Request(admin, user.ID, request)
	if err != nil {
		t.Fatal(err)
	}
	// 先只调走 Docker 连接，再调走主机，验证两个身份都必须留在原部门。
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", runtimeID).Update("department_id", "other-department").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTarget(admin, target.ID, input); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("超管选择了其他部门的 Docker 连接: %v", err)
	}
	if err := db.Model(&model.Host{}).Where("uuid = ?", dockerTestHostID).Update("department_id", "other-department").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTarget(admin, user.ID, input); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("超管选择了跨部门主机: %v", err)
	}
	scope.UserID, scope.AllDepartments = "operator", false
	member := database.WithDepartmentScope(worker, scope)
	if _, err := s.CreateTarget(member, scope.UserID, input); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("普通成员选择了跨部门主机: %v", err)
	}
	if _, err := s.Request(admin, user.ID, request); err == nil {
		t.Fatal("超管通过已保存目标再次提交了跨部门部署")
	}
	if err := s.Run(worker, record.ID); !errors.Is(err, ErrExecutionAuthorization) || contacts.Load() != 0 {
		t.Fatalf("队列执行前没有拒绝已调离的主机: %v, 请求次数 %d", err, contacts.Load())
	}
	if _, err := s.runtimeSnapshotKey(admin, record); err == nil {
		t.Fatal("超管读取了其他部门的主机快照")
	}
	if _, err := s.runtimeSnapshotKey(s.runtimeCollectionContext(worker, record), record); err == nil {
		t.Fatal("后台采集借用了超管的跨部门权限")
	}
}

func TestSuperuserCannotPinForeignSSHHost(t *testing.T) {
	s, db, _ := newDeploymentTestService(t)
	user := model.User{ID: "deployment-admin", Username: "deployment-admin", IsSuperuser: true, IsActive: true}
	project := model.Project{ID: "ordinary-project", Name: "项目", DepartmentID: "project-department", IsActive: true}
	for _, item := range []any{&user, &project, &model.HostCapability{HostID: dockerTestHostID, Kind: model.HostCapabilitySSH, Status: model.HostCapabilityReady}} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: user.ID, ProjectID: project.ID, DepartmentID: project.DepartmentID, AllDepartments: true})
	input := TargetInput{Name: "主机脚本", Platform: model.DeploymentSSH, HostIDs: []string{dockerTestHostID}}
	if _, err := s.CreateTarget(ctx, user.ID, input); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("超管通过主机编号指定了项目外部门的主机: %v", err)
	}
	input.HostIDs, input.EnvironmentID = nil, dockerTestEnvironmentID
	if _, err := s.CreateTarget(ctx, user.ID, input); err == nil {
		t.Fatal("超管通过旧主机组指定了项目外部门的主机")
	}
	// 旧方案在全局主机管理页触发重新解析时，仍以原方案的部门为准。
	legacy := model.DeploymentTarget{ID: "legacy-target", ProjectID: project.ID, DepartmentID: project.DepartmentID, Name: "旧目标", Platform: model.DeploymentSSH, EnvironmentID: dockerTestEnvironmentID}
	plan := model.DeploymentPlan{ID: "legacy-plan", ProjectID: project.ID, DepartmentID: project.DepartmentID, Name: "旧方案", Kind: model.DeploymentPlanScript, DeploymentTargetID: legacy.ID}
	for _, item := range []any{&legacy, &plan} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	manage := database.WithDepartmentScope(t.Context(), database.DepartmentScope{UserID: user.ID, DepartmentID: user.DepartmentID, AllDepartments: true})
	if err := s.ReconcileEnvironmentTargets(manage, db, dockerTestEnvironmentID); !errors.Is(err, ErrEnvironmentTargetUnavailable) {
		t.Fatalf("全局调整主机组时为其他部门的旧目标分配了主机: %v", err)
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
