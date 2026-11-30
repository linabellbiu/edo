package access

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"edo/internal/model"
)

// 不同部门可以有同名项目（例如各自的「默认项目」），可分配列表必须带上部门名称，避免选择框出现两个一样的选项。
func TestAssignableProjectsDisambiguatesSameNameAcrossDepartments(t *testing.T) {
	db, service := newRolePolicySyncTestService(t, "assignable_project_departments")
	now := time.Now().UTC()
	departments := []model.Department{
		{ID: uuid.NewString(), Name: "研发部", IsActive: true, CreatedAt: now, UpdatedAt: now},
		{ID: uuid.NewString(), Name: "运维部", IsActive: true, CreatedAt: now, UpdatedAt: now},
	}
	if err := db.Create(&departments).Error; err != nil {
		t.Fatal(err)
	}
	projects := []model.Project{
		{ID: uuid.NewString(), DepartmentID: departments[0].ID, Name: "默认项目", IsActive: true, IsDefault: true, CreatedAt: now, UpdatedAt: now},
		{ID: uuid.NewString(), DepartmentID: departments[1].ID, Name: "默认项目", IsActive: true, IsDefault: true, CreatedAt: now, UpdatedAt: now},
	}
	if err := db.Create(&projects).Error; err != nil {
		t.Fatal(err)
	}
	admin := model.User{ID: uuid.NewString(), Username: "assignable_admin", DepartmentID: departments[0].ID, IsActive: true, IsSuperuser: true, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	items, err := service.AssignableProjects(context.Background(), &admin)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	sameName := 0
	for _, item := range items {
		if item.DepartmentName == "" {
			t.Fatalf("可分配项目缺少部门名称，无法区分同名项目: %+v", item)
		}
		if item.Name != "默认项目" {
			continue
		}
		sameName++
		names[item.ID] = item.DepartmentName
	}
	// 默认部门自带一个「默认项目」，再加本用例两个部门各自的同名项目。
	if sameName < 3 || names[projects[0].ID] != "研发部" || names[projects[1].ID] != "运维部" {
		t.Fatalf("同名项目未按部门区分: %+v", names)
	}
}
