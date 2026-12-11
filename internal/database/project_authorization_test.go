package database

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"edo/internal/config"
	"edo/internal/model"
)

// 使用专用空库运行三数据库新建、087升级、重复迁移及继续写入验证。
// EDO_PROJECT_AUTH_TEST_DRIVER=postgres|mysql 时必须显式提供独立 DSN，不允许静默跳过。
func TestIndependentProjectAuthorizationMigration(t *testing.T) {
	driver := os.Getenv("EDO_PROJECT_AUTH_TEST_DRIVER")
	dsn := os.Getenv("EDO_PROJECT_AUTH_TEST_DSN")
	if driver == "" {
		driver = "sqlite"
	}
	if driver == "sqlite" && dsn == "" {
		dsn = filepath.Join(t.TempDir(), "project-authorization.db")
	}
	if driver != "sqlite" && driver != "postgres" && driver != "mysql" {
		t.Fatal("项目授权迁移测试驱动无效")
	}
	if dsn == "" {
		t.Fatal("项目授权迁移测试缺少独立数据库连接")
	}
	db, err := Open(context.Background(), config.Database{Driver: driver, DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 2}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Close(db) })
	tables, err := db.Migrator().GetTables()
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) > 0 {
		t.Fatal("项目授权迁移测试必须使用空的独立数据库")
	}
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	assertProjectAuthorizationTables(t, db)
	now := time.Now().UTC()
	project := model.Project{ID: uuid.NewString(), DepartmentID: DefaultDepartmentID, Name: "保留旧授权", IsActive: true, CreatedAt: now, UpdatedAt: now}
	user := model.User{ID: uuid.NewString(), Username: "project_migration_member", DepartmentID: DefaultDepartmentID, IsActive: true, AuthVersion: 1}
	role := model.Role{ID: uuid.NewString(), Name: "migration_project_role", DisplayName: "旧角色", CreatedAt: now, UpdatedAt: now}
	for _, item := range []any{&project, &user, &role, &model.ProjectMember{ProjectID: project.ID, UserID: user.ID, CreatedAt: now}, &model.UserRole{UserID: user.ID, RoleID: role.ID, CreatedAt: now}, &model.RolePermission{RoleID: role.ID, Permission: "application.read", CreatedAt: now}, &model.UserPermission{UserID: user.ID, Permission: "application.update", Effect: model.PermissionDeny, CreatedAt: now, UpdatedAt: now}} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 复现087之后没有新关系表的布局，旧项目与授权保持原值。
	for _, item := range []any{&model.ProjectMemberPermission{}, &model.ProjectMemberRole{}, &model.ProjectAuthorization{}} {
		if err := db.Migrator().DropTable(item); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("version = ?", "202612110088").Delete(&model.SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	assertProjectAuthorizationTables(t, db)
	for _, item := range []any{&model.ProjectAuthorization{}, &model.ProjectMemberRole{}, &model.ProjectMemberPermission{}} {
		var count int64
		if err := db.Model(item).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("升级自动改写旧授权: %T count=%d err=%v", item, count, err)
		}
	}
	var count int64
	for _, check := range []struct {
		value     any
		condition string
		args      []any
	}{
		{&model.ProjectMember{}, "project_id = ? AND user_id = ?", []any{project.ID, user.ID}},
		{&model.UserRole{}, "user_id = ? AND role_id = ?", []any{user.ID, role.ID}},
		{&model.UserPermission{}, "user_id = ? AND permission = ? AND effect = ?", []any{user.ID, "application.update", model.PermissionDeny}},
	} {
		if err := db.Model(check.value).Where(check.condition, check.args...).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("旧授权丢失: %T count=%d err=%v", check.value, count, err)
		}
	}
	state := model.ProjectAuthorization{ID: uuid.NewString(), ProjectID: project.ID, Revision: uuid.NewString(), UpdatedAt: now}
	binding := model.ProjectMemberRole{ID: uuid.NewString(), ProjectID: project.ID, UserID: user.ID, RoleID: role.ID, CreatedAt: now}
	override := model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: project.ID, UserID: user.ID, Permission: "application.update", Effect: model.PermissionDeny, CreatedAt: now}
	for _, item := range []any{&state, &binding, &override} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	if state.RowID == 0 || binding.RowID == 0 || override.RowID == 0 {
		t.Fatal("新增授权没有数据库自增内部主键")
	}
	duplicate := binding
	duplicate.RowID = 0
	duplicate.ID = uuid.NewString()
	if err := db.Create(&duplicate).Error; err == nil {
		t.Fatal("允许重复项目成员角色")
	}
	duplicateOverride := override
	duplicateOverride.RowID = 0
	duplicateOverride.ID = uuid.NewString()
	if err := db.Create(&duplicateOverride).Error; err == nil {
		t.Fatal("允许重复项目成员权限例外")
	}
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	next := binding
	next.RowID = 0
	next.ID = uuid.NewString()
	next.UserID = uuid.NewString()
	if err := db.Create(&next).Error; err != nil || next.RowID <= binding.RowID {
		t.Fatalf("重复迁移后不能继续生成内部行号: %v", err)
	}
	var stored model.ProjectMemberRole
	if err := db.First(&stored, "uuid = ?", binding.ID).Error; err != nil || stored.ProjectID != project.ID || stored.UserID != user.ID || stored.RoleID != role.ID {
		t.Fatalf("重复迁移改变UUID关系: %+v %v", stored, err)
	}
}

func assertProjectAuthorizationTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, value := range []any{&model.ProjectAuthorization{}, &model.ProjectMemberRole{}, &model.ProjectMemberPermission{}} {
		if !db.Migrator().HasTable(value) || !db.Migrator().HasColumn(value, "id") || !db.Migrator().HasColumn(value, "uuid") {
			t.Fatalf("项目授权模型缺失自增主键或UUID: %T", value)
		}
	}
}
