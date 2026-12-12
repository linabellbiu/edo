package deployment

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/deliverymetrics"
	"edo/internal/model"
	"edo/internal/testutil"
)

func TestDeliveryOverviewScopeDurationsAndApps(t *testing.T) {
	db := testutil.NewDatabase(t)
	if err := db.Create(&model.GitRepository{ID: "repo", Name: "repo", ProjectID: "p"}).Error; err != nil {
		t.Fatal(err)
	}
	s := &Service{db: db}
	now := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	w := deliverymetrics.NewWindow(now, 30)
	ctx := database.WithDepartmentScope(context.Background(), database.DepartmentScope{ProjectID: "p", AllDepartments: true})
	if err := db.Create(&[]model.Application{{RepositoryID: "repo", ID: "app", Name: "web", ProjectID: "p"}, {RepositoryID: "repo", ID: "unused", Name: "unused", ProjectID: "p"}, {RepositoryID: "repo", ID: "invisible", Name: "hidden", ProjectID: "q"}}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.User{ID: "actor", Username: "operator", Nickname: "维护员"}).Error; err != nil {
		t.Fatal(err)
	}
	var records []model.DeploymentRecord
	start, finish := now.Add(-2*time.Second), now
	add := func(project string, created time.Time, status model.DeploymentStatus, from, to *time.Time) {
		records = append(records, model.DeploymentRecord{ID: fmt.Sprintf("dep-%d", len(records)), ProjectID: project, ApplicationID: "app", CreatedAt: created, StartedAt: from, FinishedAt: to, Status: status, Operation: model.DeploymentRelease, ImageDisplay: "web:v1", TargetName: "test", RequestedBy: "actor"})
	}
	for range 205 {
		add("p", w.Start.UTC(), model.DeploymentSucceeded, nil, nil)
	}
	add("q", now, model.DeploymentFailed, &start, &finish)
	add("p", now.Add(-10*time.Hour), model.DeploymentSucceeded, nil, nil)
	add("p", now, model.DeploymentSucceeded, &start, &finish)
	add("p", now, model.DeploymentQueued, nil, nil)
	add("p", now, model.DeploymentFailed, &finish, &start)
	records[len(records)-1].Operation = model.DeploymentRollback
	if err := db.CreateInBatches(&records, 32).Error; err != nil {
		t.Fatal(err)
	}
	result, err := s.DeliveryOverview(ctx, w, true, true)
	if err != nil {
		t.Fatal(err)
	}
	day := result.Days[29]
	if result.Days[0].Total != 205 || result.Days[28].Total != 1 || day.Total != 3 || day.Timed != 1 || day.Succeeded != 1 || day.Failed != 1 || day.Rollbacks != 1 || math.Abs(day.DurationMS-2000) > 1 {
		t.Fatalf("统计范围或耗时错误: %+v", result)
	}
	if len(result.Recent) != 6 || result.Recent[0].ApplicationName != "web" || result.Recent[0].RequestedBy != "维护员" || result.Recent[0].Version != "web:v1" {
		t.Fatalf("最近发布错误: %+v", result.Recent)
	}
	result, err = s.DeliveryOverview(ctx, w, false, false)
	if err != nil || result.Recent[0].ApplicationName != "" || result.Recent[0].RequestedBy != "actor" {
		t.Fatalf("无权关联应用及用户时不应读取名称: %+v %v", result.Recent, err)
	}
	states, err := s.ApplicationDeliveryStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, row := range states {
		counts[row.State] = row.Total
	}
	if len(counts) != 2 || counts["failed"] != 1 || counts["undeployed"] != 1 {
		t.Fatalf("未按应用最新发布统计: %+v", counts)
	}
}
