package database

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/model"
)

func TestProjectDepartmentMigration(t *testing.T) {
	exerciseProjectDepartmentUpgrade(t, openGlobalDefaultProjectDatabase(t))
}

// 同一流程也由 TestExternalDatabaseMigration 在 MySQL、PostgreSQL 独立测试库中执行。
func exerciseProjectDepartmentUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	must(db.Model(&model.ProjectDepartment{}).Count(&count).Error)
	if count != 0 {
		t.Fatal("测试库已有部门授权，不能模拟旧版本")
	}

	first := model.Department{ID: uuid.NewString(), Name: "项目授权甲"}
	second := model.Department{ID: uuid.NewString(), Name: "项目授权乙", ParentID: first.ID}
	owned := model.Project{ID: uuid.NewString(), DepartmentID: first.ID, Name: "原部门项目", IsActive: true}
	shared := model.Project{ID: uuid.NewString(), DepartmentID: DefaultDepartmentID, Name: "部门共享项目", IsActive: true}
	member := model.User{ID: uuid.NewString(), Username: "department_access_a", DepartmentID: first.ID}
	child := model.User{ID: uuid.NewString(), Username: "department_access_b", DepartmentID: second.ID}
	direct := model.ProjectMember{ProjectID: shared.ID, UserID: member.ID, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	for _, row := range []any{&first, &second, &owned, &shared, &member, &child, &direct} {
		must(db.Create(row).Error)
		defer func() {
			if err := db.Delete(row).Error; err != nil {
				t.Errorf("清理合成测试数据 %T 失败: %v", row, err)
			}
		}()
	}
	// 还原仅有显式个人授权的版本，升级后不能按项目归属扩大成员范围。
	must(db.Migrator().DropTable(&model.ProjectDepartment{}))
	must(db.Where("version = ?", "202612120093").Delete(&model.SchemaMigration{}).Error)
	must(Migrate(t.Context(), db))
	must(VerifyMigrations(t.Context(), db))
	must(db.Model(&model.ProjectDepartment{}).Count(&count).Error)
	if count != 0 {
		t.Fatal("旧项目自动授权给了所属部门")
	}

	type Source struct {
		DirectAccess, DepartmentAccess bool
	}
	check := func(userID string, expected map[string]Source) {
		t.Helper()
		var got []struct {
			model.ProjectMember
			Source
		}
		must(EffectiveProjectMembers(db).Where("user_id = ?", userID).Scan(&got).Error)
		if len(got) != len(expected) {
			t.Fatalf("成员未去重或默认资格错误，实际 %+v，期望 %+v", got, expected)
		}
		for _, row := range got {
			want, ok := expected[row.ProjectID]
			if !ok || row.UserID != userID || row.Source != want {
				t.Fatalf("项目来源错误，实际 %+v，期望 %+v", row, expected)
			}
			delete(expected, row.ProjectID)
			if row.DirectAccess {
				if row.RowID != direct.RowID || !row.CreatedAt.Equal(direct.CreatedAt) {
					t.Fatalf("个人授权身份或时间发生变化: %+v", row)
				}
			} else if row.RowID != 0 || !row.CreatedAt.IsZero() {
				t.Fatalf("虚构个人成员行: %+v", row)
			}
		}
	}
	check(member.ID, map[string]Source{shared.ID: {true, false}})
	check(child.ID, map[string]Source{GlobalDefaultProjectID(): {}})

	grants := []model.ProjectDepartment{
		{ProjectID: shared.ID, DepartmentID: first.ID},
		{ProjectID: owned.ID, DepartmentID: first.ID},
		{ProjectID: shared.ID, DepartmentID: second.ID},
	}
	admin := db.WithContext(WithDepartmentScope(t.Context(), DepartmentScope{AllDepartments: true}))
	must(admin.Create(grants[:2]).Error)
	defer func() {
		if err := db.Where("department_id IN ?", []string{first.ID, second.ID}).Delete(&model.ProjectDepartment{}).Error; err != nil {
			t.Errorf("清理部门授权失败: %v", err)
		}
	}()
	if grants[0].RowID == 0 || grants[1].RowID <= grants[0].RowID {
		t.Fatalf("部门授权缺少独立自增主键: %+v", grants)
	}
	if err := admin.Create(&model.ProjectDepartment{ProjectID: shared.ID, DepartmentID: first.ID}).Error; !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("项目和部门的唯一约束异常: %v", err)
	}
	check(member.ID, map[string]Source{shared.ID: {true, true}, owned.ID: {false, true}})
	check(child.ID, map[string]Source{GlobalDefaultProjectID(): {}})

	must(Migrate(t.Context(), db))
	must(admin.Create(&grants[2]).Error)
	check(child.ID, map[string]Source{shared.ID: {false, true}})
	must(db.Model(&shared).UpdateColumn("is_active", false).Error)
	check(child.ID, map[string]Source{shared.ID: {false, true}})
	must(db.Model(&member).UpdateColumn("department_id", second.ID).Error)
	check(member.ID, map[string]Source{shared.ID: {true, true}})
	must(db.Model(&second).UpdateColumn("is_active", false).Error)
	check(child.ID, map[string]Source{GlobalDefaultProjectID(): {}})
	check(member.ID, map[string]Source{shared.ID: {true, false}})
	must(db.Model(&second).UpdateColumn("is_active", true).Error)
	check(child.ID, map[string]Source{shared.ID: {false, true}})
	must(admin.Delete(&grants[2]).Error)
	check(child.ID, map[string]Source{GlobalDefaultProjectID(): {}})
	check(member.ID, map[string]Source{shared.ID: {true, false}})
	must(db.Model(&model.ProjectMember{}).Where("user_id IN ?", []string{member.ID, child.ID}).Count(&count).Error)
	if count != 1 {
		t.Fatal("部门成员关系被固化为个人授权")
	}
}
