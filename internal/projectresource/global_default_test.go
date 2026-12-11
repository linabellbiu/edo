package projectresource

import (
	"edo/internal/database"
	"edo/internal/model"
	"edo/internal/testutil"
	"github.com/google/uuid"
	"testing"
)

func TestGlobalDefaultRawCatalogKeepsResourceDepartmentScope(t *testing.T) {
	db := testutil.NewDatabase(t)
	other := model.Department{ID: uuid.NewString(), Name: "合成全局目录部门", IsActive: true}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	id := database.GlobalDefaultProjectID()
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
}
