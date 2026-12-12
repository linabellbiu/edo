package access

import (
	"errors"
	"slices"
	"testing"

	"edo/internal/audit"
	"edo/internal/database"
	"edo/internal/model"
	"github.com/google/uuid"
)

func TestGlobalDefaultSwitchPreservesProjectGrantsAndData(t *testing.T) {
	f := independentFixture(t)
	ctx := t.Context()
	initial, err := database.CurrentDefaultProjectID(ctx, f.db)
	if err != nil {
		t.Fatal(err)
	}
	f.save(t, f.projectA, f.writer.Role.ID)
	deny := model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: f.projectA.ID, UserID: f.member.ID, Permission: "application.update", Effect: model.PermissionDeny}
	if err := f.db.Create(&deny).Error; err != nil {
		t.Fatal(err)
	}
	fallback, err := f.service.CreateUser(ctx, "switch_fallback", "自动成员", "password", []string{f.reader.Role.ID})
	if err != nil {
		t.Fatal(err)
	}
	oldScope := f.ctx(fallback, &model.Project{ID: initial, DepartmentID: fallback.DepartmentID})
	stale, err := NewService(f.db)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := stale.HasPermission(oldScope, fallback, "application.read"); err != nil || !ok {
		t.Fatalf("未建立旧的兜底权限 %v", err)
	}
	if err := f.db.Model(&model.Project{}).Where("uuid = ?", initial).Update("description", "保留自定义描述").Error; err != nil {
		t.Fatal(err)
	}
	repo := model.GitRepository{ID: uuid.NewString(), Name: "原有仓库", ProjectID: initial, DepartmentID: fallback.DepartmentID}
	if err := f.db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SetGlobalDefaultProject(ctx, f.admin, f.projectA.ID, initial, audit.RecordInput{}); err != nil {
		t.Fatal(err)
	}
	if ok, err := stale.HasPermission(oldScope, fallback, "application.read"); err != nil || ok {
		t.Fatalf("旧策略仍可使用已失效的兜底资格 %v", err)
	}
	for _, test := range []struct {
		user *model.User
		want string
	}{{fallback, f.projectA.ID}, {f.member, f.projectB.ID}} {
		rows, err := f.service.Projects(ctx, test.user)
		if err != nil || len(rows) != 1 || rows[0].ID != test.want {
			t.Fatalf("切换后用户项目错误 %+v %v", rows, err)
		}
	}
	if err := f.service.DeleteProject(ctx, f.admin, f.projectA.ID); !errors.Is(err, ErrProjectDefault) {
		t.Fatalf("新默认项目可删除 %v", err)
	}
	if err := f.service.UpdateProject(ctx, f.admin, f.projectA.ID, "停用", "", false); !errors.Is(err, ErrProjectDefault) {
		t.Fatalf("新默认项目可停用 %v", err)
	}
	// 保存当前有效成员的授权时，不得删除仍属于普通项目乙的隐藏成员在甲中的配置。
	f.save(t, f.projectA, "")
	after := []model.GitRepository{{ID: uuid.NewString(), Name: "新增甲"}, {ID: uuid.NewString(), Name: "新增乙"}}
	if err := f.db.WithContext(database.WithDepartmentScope(ctx, database.DepartmentScope{DepartmentID: fallback.DepartmentID})).Create(&after).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range after {
		if row.ProjectID != f.projectA.ID || row.DepartmentID != fallback.DepartmentID {
			t.Fatalf("无显式项目的记录未使用新默认项目 %s", row.ProjectID)
		}
	}
	if err := database.Migrate(ctx, f.db); err != nil {
		t.Fatal(err)
	}
	restored, err := f.service.SetGlobalDefaultProject(ctx, f.admin, initial, f.projectA.ID, audit.RecordInput{})
	if err != nil || restored.Description != "保留自定义描述" {
		t.Fatalf("重启或切回后项目资料错误 %+v %v", restored, err)
	}
	fresh, err := FreshProjectPermissions(f.db, f.ctx(f.member, f.projectA), f.member.ID, f.projectA.ID)
	if err != nil || !slices.Contains(fresh.Roles, f.writer.Role.ID) || !fresh.Permissions["application.read"] || fresh.Permissions["application.update"] {
		t.Fatalf("原项目独立授权或拒绝丢失 %v", err)
	}
	var stored model.GitRepository
	if err := f.db.First(&stored, "uuid = ?", repo.ID).Error; err != nil || stored.ProjectID != initial || stored.DepartmentID != repo.DepartmentID {
		t.Fatalf("原有资源的归属改变 %v", err)
	}
}

func TestGlobalDefaultSwitchConcurrentAndStaleIdentity(t *testing.T) {
	f := independentFixture(t)
	ctx := t.Context()
	initial, err := database.CurrentDefaultProjectID(ctx, f.db)
	if err != nil {
		t.Fatal(err)
	}
	stale := *f.admin
	stale.AuthVersion++
	for _, actor := range []*model.User{&stale, f.member} {
		if _, err := f.service.SetGlobalDefaultProject(ctx, actor, f.projectA.ID, initial, audit.RecordInput{}); !errors.Is(err, ErrAccessDelegationDenied) {
			t.Fatalf("身份已变化或仅具备成员管理权限时未拒绝 %v", err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []string{f.projectA.ID, f.projectB.ID} {
		go func() {
			<-start
			_, err := f.service.SetGlobalDefaultProject(ctx, f.admin, id, initial, audit.RecordInput{})
			results <- err
		}()
	}
	close(start)
	var successes, conflicts int
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrProjectDefaultChanged):
			conflicts++
		default:
			t.Fatalf("并发切换异常 %v", err)
		}
	}
	next, err := database.CurrentDefaultProjectID(ctx, f.db)
	if successes != 1 || conflicts != 1 || err != nil || (next != f.projectA.ID && next != f.projectB.ID) {
		t.Fatalf("并发切换未保留唯一结果 %d %d %s %v", successes, conflicts, next, err)
	}
	var count int64
	if err := f.db.Model(&model.AuditLog{}).Where("action = ? AND resource_id = ?", PermissionProjectDefaultSet, next).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("成功审计数不准确 %d %v", count, err)
	}
}
