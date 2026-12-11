package department

import (
	"context"
	"errors"
	"testing"
	"time"

	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
	"github.com/google/uuid"
)

func TestDepartmentCreateDoesNotCreateInitialProject(t *testing.T) {
	db := testutil.NewDatabase(t)
	s := NewService(db)
	ctx := context.Background()
	var before int64
	if err := db.Model(&model.Project{}).Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	department, err := s.Create(ctx, Input{Name: "合成无初始项目-" + uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	var after int64
	if err := db.Model(&model.Project{}).Count(&after).Error; err != nil || before != after {
		t.Fatalf("新增部门不能创建初始项目: before=%d after=%d err=%v", before, after, err)
	}
	if err := s.Delete(ctx, department.ID); err != nil {
		t.Fatal(err)
	}
	var defaults []model.Project
	if err := db.Where("is_default = ?", true).Find(&defaults).Error; err != nil || len(defaults) != 1 || defaults[0].ID != database.GlobalDefaultProjectID() {
		t.Fatalf("增删部门改变了全局默认项目: %+v %v", defaults, err)
	}
}

func TestDepartmentDeletePreservesFormerDefaultProjectsAndMembers(t *testing.T) {
	db := testutil.NewDatabase(t)
	s := NewService(db)
	ctx := context.Background()
	for _, isDefault := range []bool{false, true} {
		department, err := s.Create(ctx, Input{Name: "合成保留项目部门-" + uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		project := model.Project{ID: database.DefaultProjectID(department.ID), DepartmentID: department.ID, Name: "合成旧默认", Description: "用户修改说明", IsDefault: isDefault, IsActive: true}
		member := model.ProjectMember{ProjectID: project.ID, UserID: uuid.NewString(), CreatedAt: time.Now().UTC()}
		for _, row := range []any{&project, &member} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Delete(ctx, department.ID); !errors.Is(err, ErrDepartmentInUse) {
			t.Fatalf("有保留项目的部门不能删除: is_default=%v err=%v", isDefault, err)
		}
		var retained model.Project
		if err := db.First(&retained, "uuid = ?", project.ID).Error; err != nil || retained.Name != project.Name || retained.Description != project.Description || retained.IsDefault != isDefault {
			t.Fatalf("删除部门改写了旧项目: %+v %v", retained, err)
		}
		var retainedMember model.ProjectMember
		if err := db.First(&retainedMember, "id = ?", member.RowID).Error; err != nil || retainedMember.ProjectID != project.ID || retainedMember.UserID != member.UserID {
			t.Fatalf("删除部门改写了旧项目成员: %+v %v", retainedMember, err)
		}
	}
}

func TestDepartmentDeleteDoesNotTouchProjectAtHistoricalUUID(t *testing.T) {
	db := testutil.NewDatabase(t)
	s := NewService(db)
	ctx := context.Background()
	department, err := s.Create(ctx, Input{Name: "合成历史部门-" + uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	project := model.Project{ID: database.DefaultProjectID(department.ID), DepartmentID: database.DefaultDepartmentID, Name: "合成已调整归属-" + uuid.NewString(), IsActive: true}
	member := model.ProjectMember{ProjectID: project.ID, UserID: uuid.NewString(), CreatedAt: time.Now().UTC()}
	for _, row := range []any{&project, &member} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Delete(ctx, department.ID); err != nil {
		t.Fatal(err)
	}
	for _, read := range []struct {
		row any
		id  uint64
	}{{&model.Project{}, project.RowID}, {&model.ProjectMember{}, member.RowID}} {
		if err := db.First(read.row, "id = ?", read.id).Error; err != nil {
			t.Fatalf("不得按旧推导 UUID 清理其他项目或成员: %v", err)
		}
	}
}
