package deployment

import (
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/dockerengine"
	"edo/internal/model"
)

func TestCachedDomainPortsOnlyUsesFreshMatchingStackSnapshot(t *testing.T) {
	s, db, endpoint := newDeploymentTestService(t)
	record := model.DeploymentRecord{
		ID: "deployment", ProjectID: database.DefaultProjectID(database.DefaultDepartmentID), DepartmentID: database.DefaultDepartmentID,
		HostID: dockerTestHostID, ApplicationID: "app", RuntimeID: endpoint, Platform: model.DeploymentSSH,
		DeploymentPlanKind: model.DeploymentPlanComposeStack, UpdatedAt: time.Now().UTC(),
	}
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{ProjectID: record.ProjectID, DepartmentID: record.DepartmentID})
	key, err := s.runtimeSnapshotKey(ctx, &record)
	if err != nil {
		t.Fatal(err)
	}
	missing := func(r model.DeploymentRecord) {
		t.Helper()
		if result, ok := s.CachedDomainPorts(ctx, &r); ok || result != nil {
			t.Fatalf("意外命中过期或其他实例的端口快照: %+v", result)
		}
	}
	missing(record)
	state := &RuntimeState{DeploymentID: record.ID, Services: []dockerengine.ComposeServiceState{{Name: "app", Containers: []dockerengine.ComposeContainerState{
		{Running: true, Ports: []dockerengine.ComposeContainerPort{{HostPort: "18080", ContainerPort: "8080/tcp"}}},
	}}}}
	s.runtimeSnapshots.Put(key, state, time.Now().Add(-time.Minute))
	missing(record)
	s.runtimeSnapshots.Put(key, state, time.Now())
	if got, ok := s.CachedDomainPorts(ctx, &record); !ok || len(got) != 1 || got[0].Name != "app" || got[0].Containers[0].Ports[0].HostPort != "18080" {
		t.Fatalf("未复用准确端口: %+v", got)
	}
	changed := record
	changed.UpdatedAt = changed.UpdatedAt.Add(time.Second)
	missing(changed)
	changed = record
	changed.ID = "different"
	missing(changed)
	if err := db.Model(&model.DockerEndpoint{}).Where("uuid = ?", endpoint).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	missing(record)
}
