package deployment

import (
	"context"
	"errors"
	"testing"

	"edo/internal/database"
	"edo/internal/model"
)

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
