package dockerengine

import (
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
)

func TestContainerOverviewCountsFreshAndCurrentConnectionOnly(t *testing.T) {
	s, db := newMonitorTestService(t)
	ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: database.DefaultDepartmentID, ProjectID: database.DefaultProjectID(database.DefaultDepartmentID)})
	endpoint := model.DockerEndpoint{ID: "overview", Name: "overview", IsActive: true}
	if err := db.WithContext(ctx).Create(&endpoint).Error; err != nil {
		t.Fatal(err)
	}
	_, key, err := s.containerSnapshotTarget(ctx, endpoint.ID)
	if err != nil {
		t.Fatal(err)
	}
	items := []Container{{State: "dead"}, {State: "restarting"}, {State: "running", Status: "Up 3 hours (unhealthy)"}, {State: "running"}, {State: "exited"}}
	s.containerSnapshots.Put(key, items, time.Now())
	got, err := s.ContainerOverview(ctx)
	if err != nil || got.Total != 5 || got.Abnormal != 3 {
		t.Fatalf("异常状态统计错误: %+v %v", got, err)
	}
	if err := db.WithContext(ctx).Model(&endpoint).Update("updated_at", time.Now().Add(time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	got, err = s.ContainerOverview(ctx)
	if err != nil || got.Total != 0 || got.Unavailable == 0 {
		t.Fatalf("连接变化后复用了旧快照: %+v %v", got, err)
	}
}
