package database

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"edo/internal/config"
	"edo/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func openGlobalDefaultProjectDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(context.Background(), config.Database{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "global-project.db"), MaxOpenConns: 1, MaxIdleConns: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestGlobalDefaultProjectUpgradePreservesProjectsAndRelations(t *testing.T) {
	verifyGlobalDefaultProjectUpgrade(t, openGlobalDefaultProjectDatabase(t))
}

// 外部数据库必须是独立空库；显式选择驱动后缺少配置直接失败。
func TestGlobalDefaultProjectMigrationOnSelectedDatabase(t *testing.T) {
	driver := os.Getenv("EDO_TEST_DATABASE_DRIVER")
	if driver == "" || driver == "sqlite" {
		verifyGlobalDefaultProjectUpgrade(t, openGlobalDefaultProjectDatabase(t))
		return
	}
	var dsn string
	switch driver {
	case "postgres":
		dsn = os.Getenv("EDO_TEST_POSTGRES_DSN")
	case "mysql":
		dsn = os.Getenv("EDO_TEST_MYSQL_DSN")
	default:
		t.Fatal("不支持的测试数据库")
	}
	if dsn == "" {
		t.Fatal("真实迁移测试缺少独立数据库连接")
	}
	db, err := Open(t.Context(), config.Database{Driver: driver, DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 2}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	tables, err := db.Migrator().GetTables()
	if err != nil || len(tables) != 0 {
		t.Fatalf("真实迁移测试必须使用空库: tables=%d err=%v", len(tables), err)
	}
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	verifyGlobalDefaultProjectUpgrade(t, db)
	verifyEffectiveProjectMembers(t, db)
}

func verifyGlobalDefaultProjectUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	departmentID := uuid.NewString()
	department := model.Department{ID: departmentID, Name: "合成研发部", IsActive: true}
	if err := db.Create(&department).Error; err != nil {
		t.Fatal(err)
	}
	// 旧默认的 UUID 不变，canonical 的部门也只是保留的元数据。
	if err := db.Model(&model.Project{}).Where("uuid = ?", GlobalDefaultProjectID()).Updates(map[string]any{"name": "自定义兜底名称", "description": "保留用户说明", "department_id": departmentID}).Error; err != nil {
		t.Fatal(err)
	}
	oldDefault := model.Project{ID: DefaultProjectID(departmentID), DepartmentID: departmentID, Name: "自定义旧项目", Description: "旧项目用户说明", IsDefault: true, IsActive: true}
	if err := db.Create(&oldDefault).Error; err != nil {
		t.Fatal(err)
	}
	var beforeProjects []model.Project
	if err := db.Order("id").Find(&beforeProjects).Error; err != nil {
		t.Fatal(err)
	}
	var beforeMembers []model.ProjectMember
	var beforeResources []model.GitRepository
	for _, project := range beforeProjects {
		member := model.ProjectMember{ProjectID: project.ID, UserID: uuid.NewString(), CreatedAt: time.Now().UTC()}
		resource := model.GitRepository{ID: uuid.NewString(), ProjectID: project.ID, DepartmentID: departmentID, Name: "合成仓库-" + project.ID}
		for _, row := range []any{&member, &resource} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Order("id").Find(&beforeMembers).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Order("id").Find(&beforeResources).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("version = ?", "202612110090").Delete(&model.SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		// 再次直接执行也必须幂等，不能补写或删除显式成员。
		if err := db.Transaction(migrateGlobalDefaultProject); err != nil {
			t.Fatal(err)
		}
	}
	var afterProjects []model.Project
	var afterMembers []model.ProjectMember
	var afterResources []model.GitRepository
	for _, read := range []any{&afterProjects, &afterMembers, &afterResources} {
		if err := db.Order("id").Find(read).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := range beforeProjects {
		beforeProjects[i].IsDefault = beforeProjects[i].ID == GlobalDefaultProjectID()
	}
	if !reflect.DeepEqual(beforeProjects, afterProjects) || !reflect.DeepEqual(beforeMembers, afterMembers) || !reflect.DeepEqual(beforeResources, afterResources) {
		t.Fatalf("升级改写项目、成员或资源: projects=%+v members=%+v resources=%+v", afterProjects, afterMembers, afterResources)
	}
	assertOneGlobalDefaultProject(t, db)
	if err := VerifyMigrations(ctx, db); err != nil {
		t.Fatal(err)
	}
	// 没有显式项目的新记录统一落到全局项目，但保留真实部门。
	for _, department := range []string{DefaultDepartmentID, departmentID} {
		resource := model.GitRepository{ID: uuid.NewString(), Name: "合成新增-" + department}
		scoped := WithDepartmentScope(ctx, DepartmentScope{DepartmentID: department})
		if err := db.WithContext(scoped).Create(&resource).Error; err != nil {
			t.Fatal(err)
		}
		if resource.ProjectID != GlobalDefaultProjectID() || resource.DepartmentID != department || resource.RowID == 0 {
			t.Fatalf("继续写入未使用全局默认或真实部门: %+v", resource)
		}
	}
	member := model.ProjectMember{ProjectID: oldDefault.ID, UserID: uuid.NewString(), CreatedAt: time.Now().UTC()}
	if err := db.Create(&member).Error; err != nil || member.RowID == 0 {
		t.Fatalf("升级后无法继续保存显式成员: %+v %v", member, err)
	}
}

func TestGlobalDefaultProjectCreatesMissingCanonicalWithoutRenamingProjects(t *testing.T) {
	db := openGlobalDefaultProjectDatabase(t)
	if err := db.Where("uuid = ?", GlobalDefaultProjectID()).Delete(&model.Project{}).Error; err != nil {
		t.Fatal(err)
	}
	occupied := model.Project{ID: uuid.NewString(), DepartmentID: DefaultDepartmentID, Name: "默认项目", Description: "部门的初始项目空间", IsActive: true, IsDefault: true}
	if err := db.Create(&occupied).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(migrateGlobalDefaultProject); err != nil {
		t.Fatal(err)
	}
	var retained model.Project
	if err := db.First(&retained, "uuid = ?", occupied.ID).Error; err != nil {
		t.Fatal(err)
	}
	if retained.Name != occupied.Name || retained.Description != occupied.Description || retained.IsDefault {
		t.Fatalf("不应改写用户创建的同名项目: %+v", retained)
	}
	assertOneGlobalDefaultProject(t, db)
}

func TestGlobalDefaultProjectUpdatesOnlyHistoricalBuiltinDescriptions(t *testing.T) {
	db := openGlobalDefaultProjectDatabase(t)
	if err := db.Model(&model.Project{}).Where("uuid = ?", GlobalDefaultProjectID()).UpdateColumn("description", "部门的初始项目空间").Error; err != nil {
		t.Fatal(err)
	}
	departmentID := uuid.NewString()
	if err := EnsureDepartmentProject(db, departmentID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.Transaction(migrateGlobalDefaultProject); err != nil {
			t.Fatal(err)
		}
	}
	for _, expected := range []struct{ id, description string }{{GlobalDefaultProjectID(), "未加入普通项目时使用的默认空间"}, {DefaultProjectID(departmentID), ""}} {
		var project model.Project
		if err := db.First(&project, "uuid = ?", expected.id).Error; err != nil || project.Description != expected.description {
			t.Fatalf("历史内置说明调整错误: %+v %v", project, err)
		}
	}
	assertOneGlobalDefaultProject(t, db)
}

func assertOneGlobalDefaultProject(t *testing.T, db *gorm.DB) {
	t.Helper()
	var defaults []model.Project
	if err := db.Where("is_default = ?", true).Find(&defaults).Error; err != nil || len(defaults) != 1 || defaults[0].ID != GlobalDefaultProjectID() || defaults[0].DepartmentID == "" {
		t.Fatalf("必须仅有一个全局默认项目: %+v %v", defaults, err)
	}
}
