package projectresource

import (
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
	"github.com/google/uuid"
	"testing"
)

func TestGlobalDefaultRawCatalogKeepsResourceDepartmentScope(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name := "初始默认"
		if changed {
			name = "切换默认"
		}
		t.Run(name, func(t *testing.T) {
			checkGlobalDefaultResourceScope(t, changed)
		})
	}
}

func checkGlobalDefaultResourceScope(t *testing.T, changed bool) {
	t.Helper()
	db := testutil.NewDatabase(t)
	other := model.Department{ID: uuid.NewString(), Name: "合成全局目录部门", IsActive: true}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	id := database.GlobalDefaultProjectID()
	if changed {
		if err := db.Model(&model.Project{}).Where("is_default = ?", true).UpdateColumn("is_default", false).Error; err != nil {
			t.Fatal(err)
		}
		id = uuid.NewString()
		project := model.Project{ID: id, DepartmentID: database.DefaultDepartmentID, IsActive: true, IsDefault: true, Name: "新全局默认"}
		if err := db.Create(&project).Error; err != nil {
			t.Fatal(err)
		}
	}
	own := model.GitRepository{ID: uuid.NewString(), ProjectID: id, DepartmentID: database.DefaultDepartmentID, Name: "合成甲仓库", IsActive: true}
	foreign := model.GitRepository{ID: uuid.NewString(), ProjectID: id, DepartmentID: other.ID, Name: "合成乙仓库", IsActive: true}
	for _, row := range []any{&own, &foreign} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, admin := range []bool{false, true} {
		ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: other.ID, ProjectID: id, AllDepartments: admin})
		sql, args := catalogSQL(ctx, id, false)
		var rows []resourceRow
		if err := db.WithContext(ctx).Raw("SELECT * FROM ("+sql+") r WHERE kind = ?", append(args, "repository")...).Scan(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if admin {
			if len(rows) != 2 {
				t.Fatalf("超管看不到全局所有部门: %+v", rows)
			}
		} else if len(rows) != 1 || rows[0].ID != foreign.ID {
			t.Fatalf("Raw目录未保留实际部门隔离: %+v", rows)
		}
	}
	if err := db.Model(&model.Project{}).Where("uuid = ?", id).UpdateColumn("is_default", false).Error; err != nil {
		t.Fatal(err)
	}
	next := model.Project{ID: uuid.NewString(), DepartmentID: other.ID, Name: "后续默认", IsDefault: true, IsActive: true}
	if err := db.Create(&next).Error; err != nil {
		t.Fatal(err)
	}
	for _, admin := range []bool{false, true} {
		ctx := database.WithDepartmentScope(t.Context(), database.DepartmentScope{DepartmentID: database.DefaultDepartmentID, ProjectID: id, AllDepartments: admin})
		sql, args := catalogSQL(ctx, id, false)
		var rows []resourceRow
		if err := db.WithContext(ctx).Raw("SELECT * FROM ("+sql+") r WHERE kind = ?", append(args, "repository")...).Scan(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if admin && len(rows) != 2 || !admin && (len(rows) != 1 || rows[0].ID != own.ID) {
			t.Fatalf("原项目资源范围错误，超管 %t，结果 %+v", admin, rows)
		}
	}
}
