package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/model"
)

func TestDeleteApplicationProtectsReferencesAndRetainsHistory(t *testing.T) {
	s, db, _, repositoryID := newPipelineTestService(t)
	ctx := context.Background()
	app, err := s.CreateApplication(ctx, "admin", ApplicationInput{Name: "archive_example", RepositoryID: repositoryID})
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	binding := model.ApplicationDomain{ID: uuid.NewString(), ProjectID: app.ProjectID, DepartmentID: app.DepartmentID, ApplicationID: app.ID, Name: "demo.example.com", DomainID: uuid.NewString(), Status: "active", NextAttempt: until, Claim: uuid.NewString(), ClaimUntil: &until}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	run := model.PipelineRun{ID: uuid.NewString(), ApplicationID: app.ID, WorkflowID: app.Workflows[0].ID, Status: model.PipelineRunRunning}
	if err := db.Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteApplication(ctx, app.ID); !errors.Is(err, ErrApplicationRunning) {
		t.Fatalf("未结束的流水线必须阻止删除：%v", err)
	}
	if err := db.Model(&run).Update("status", model.PipelineRunFailed).Error; err != nil {
		t.Fatal(err)
	}
	plan, err := s.CreateReleasePlan(ctx, "admin", ReleasePlanInput{Description: "删除应用引用测试", Groups: defaultReleasePlanGroups([]ReleaseApplicationInput{{ApplicationID: app.ID}})})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteApplication(ctx, app.ID); !errors.Is(err, ErrApplicationInUse) {
		t.Fatalf("发布计划的引用必须阻止删除：%v", err)
	}
	if err := s.DeleteReleasePlan(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}
	var current model.ApplicationDomain
	if err := db.Take(&current, "uuid = ?", binding.ID).Error; err != nil || current.Status != "active" {
		t.Fatalf("拒绝删除时不应回收域名: %+v %v", current, err)
	}
	if err := s.DeleteApplication(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Take(&current, "uuid = ?", binding.ID).Error; err != nil || current.Status != "releasing" || current.Message != "正在释放域名" || !current.NextAttempt.Before(until) || current.Claim != binding.Claim || current.ClaimUntil == nil || !current.ClaimUntil.Equal(until) {
		t.Fatalf("删除应用未登记域名回收或覆盖了租约: %+v %v", current, err)
	}
	if _, err := s.FindApplication(ctx, app.ID); !errors.Is(err, ErrApplicationNotFound) {
		t.Fatalf("已删除应用仍可访问：%v", err)
	}
	var rows int64
	if err := db.Model(&model.ReleaseWorkflow{}).Where("application_id = ?", app.ID).Count(&rows).Error; err != nil || rows != 0 {
		t.Fatalf("应用所属流水线仍可访问：count=%d err=%v", rows, err)
	}
	var workflow model.ReleaseWorkflow
	if err := db.Unscoped().First(&workflow, "uuid = ?", app.Workflows[0].ID).Error; err != nil || !workflow.DeletedAt.Valid {
		t.Fatalf("流水线应保留软删除记录：%v", err)
	}
	history, err := s.FindRun(ctx, run.ID)
	if err != nil || history.Application.Name != app.Name || history.RetryAllowed {
		t.Fatalf("历史运行应保留原应用名称并关闭重试入口：%+v, %v", history, err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return lockWorkflowApplication(tx, app.ID) }); !errors.Is(err, ErrApplicationNotFound) {
		t.Fatalf("迟到的流水线或发布计划写入必须拒绝已删除应用：%v", err)
	}
	if _, err := s.repositories.Find(ctx, repositoryID); err != nil {
		t.Fatalf("源代码仓库应继续保留：%v", err)
	}
}
