package database

import (
	"context"
	"io"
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

// 与其他真实迁移测试相同，此用例只能连接独立、可丢弃的测试数据库。
func TestProjectAuthorizationSchemaUpgrade(t *testing.T) {
	for _, target := range []struct{ driver, env string }{{"sqlite", ""}, {"postgres", "EDO_TEST_POSTGRES_DSN"}, {"mysql", "EDO_TEST_MYSQL_DSN"}} {
		t.Run(target.driver, func(t *testing.T) {
			selected := os.Getenv("EDO_TEST_DATABASE_DRIVER")
			if selected != "" && selected != target.driver {
				t.Skip("当前任务验证其他数据库")
			}
			dsn := os.Getenv(target.env)
			if target.driver == "sqlite" {
				dsn = filepath.Join(t.TempDir(), "authorization.db")
			} else if dsn == "" {
				if selected == target.driver {
					t.Fatal("已选择真实数据库测试，但连接配置缺失")
				}
				t.Skip("未配置独立迁移测试数据库")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			db, err := Open(ctx, config.Database{Driver: target.driver, DSN: dsn, MaxOpenConns: 2, MaxIdleConns: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = Close(db) })
			if err = Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			tables := []any{&model.ProjectMemberRole{}, &model.ProjectMemberPermission{}, &model.ProjectAuthorization{}, &model.ProjectInfrastructureHostGrant{}, &model.ProjectInfrastructureClusterGrant{}, &model.ProjectInfrastructureAuthorization{}}
			for _, table := range tables {
				var count int64
				if err = db.Model(table).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("测试库已有授权数据，不能模拟旧版本：%T count=%d err=%v", table, count, err)
				}
			}
			project := model.Project{ID: uuid.NewString(), DepartmentID: DefaultDepartmentID, Name: "合成授权升级-" + uuid.NewString(), IsActive: true}
			member := model.ProjectMember{ProjectID: project.ID, UserID: uuid.NewString(), CreatedAt: time.Now().UTC()}
			role := model.UserRole{UserID: member.UserID, RoleID: uuid.NewString(), CreatedAt: member.CreatedAt}
			override := model.UserPermission{UserID: member.UserID, Permission: "application.delete", Effect: model.PermissionDeny, CreatedAt: member.CreatedAt, UpdatedAt: member.CreatedAt}
			targetRow := model.DeploymentTarget{ID: uuid.NewString(), Name: "合成授权升级-" + uuid.NewString(), ProjectID: project.ID, DepartmentID: project.DepartmentID, Platform: model.DeploymentSSH, HostIDs: []string{uuid.NewString(), uuid.NewString()}, CreatedBy: member.UserID}
			for _, row := range []any{&project, &member, &role, &override, &targetRow} {
				if err = db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				for _, table := range tables {
					if err := db.Where("project_id = ?", project.ID).Delete(table).Error; err != nil {
						t.Errorf("清理合成授权失败：%v", err)
					}
				}
				for _, row := range []any{&targetRow, &override, &role, &member, &project} {
					if err := db.Delete(row).Error; err != nil {
						t.Errorf("清理合成旧数据失败：%v", err)
					}
				}
			})
			for _, table := range tables {
				if err = db.Migrator().DropTable(table); err != nil {
					t.Fatal(err)
				}
			}
			if err = db.Where("version IN ?", []string{"202612110088", "202612110089"}).Delete(&model.SchemaMigration{}).Error; err != nil {
				t.Fatal(err)
			}
			if err = Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			var retainedMember model.ProjectMember
			var retainedRole model.UserRole
			var retainedOverride model.UserPermission
			var retainedTarget model.DeploymentTarget
			for _, read := range []struct {
				row any
				id  uint64
			}{{&retainedMember, member.RowID}, {&retainedRole, role.RowID}, {&retainedOverride, override.RowID}, {&retainedTarget, targetRow.RowID}} {
				if err = db.First(read.row, "id = ?", read.id).Error; err != nil {
					t.Fatal(err)
				}
			}
			if retainedMember.UserID != member.UserID || retainedMember.ProjectID != project.ID || retainedRole.RoleID != role.RoleID || retainedRole.UserID != member.UserID || retainedOverride.Effect != model.PermissionDeny || retainedOverride.Permission != override.Permission || retainedTarget.ID != targetRow.ID || !reflect.DeepEqual(retainedTarget.HostIDs, targetRow.HostIDs) {
				t.Fatal("升级改写了成员、全局授权或部署目标")
			}
			for _, table := range tables {
				var count int64
				if err = db.Model(table).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("升级不能自动启用授权或生成关联：%T count=%d err=%v", table, count, err)
				}
			}
			newRows := []any{
				&model.ProjectAuthorization{ID: uuid.NewString(), ProjectID: project.ID, Revision: uuid.NewString(), UpdatedAt: member.CreatedAt},
				&model.ProjectMemberRole{ID: uuid.NewString(), ProjectID: project.ID, UserID: member.UserID, RoleID: role.RoleID, CreatedAt: member.CreatedAt},
				&model.ProjectMemberPermission{ID: uuid.NewString(), ProjectID: project.ID, UserID: member.UserID, Permission: "application.read", Effect: model.PermissionAllow, CreatedAt: member.CreatedAt},
				&model.ProjectInfrastructureAuthorization{ID: uuid.NewString(), ProjectID: project.ID, Revision: 1, UpdatedBy: member.UserID, UpdatedAt: member.CreatedAt},
				&model.ProjectInfrastructureHostGrant{ID: uuid.NewString(), ProjectID: project.ID, HostID: targetRow.HostIDs[0]},
				&model.ProjectInfrastructureClusterGrant{ID: uuid.NewString(), ProjectID: project.ID, ClusterID: uuid.NewString(), Namespaces: []string{"alpha", "beta"}},
			}
			for _, row := range newRows {
				assertAuthorizationIdentity(t, db, row)
			}
			var clusterGrant model.ProjectInfrastructureClusterGrant
			if err = db.First(&clusterGrant, "project_id = ?", project.ID).Error; err != nil || clusterGrant.AllNamespaces || !reflect.DeepEqual(clusterGrant.Namespaces, []string{"alpha", "beta"}) {
				t.Fatalf("命名空间范围未原样保存：%+v %v", clusterGrant, err)
			}
			if err = Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			if err = VerifyMigrations(ctx, db); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func assertAuthorizationIdentity(t *testing.T, db *gorm.DB, row any) {
	t.Helper()
	if err := db.Create(row).Error; err != nil {
		t.Fatal(err)
	}
	value := reflect.ValueOf(row).Elem()
	if value.FieldByName("RowID").Uint() == 0 {
		t.Fatalf("新授权没有数据库生成的自增主键：%T", row)
	}
	duplicate := reflect.New(value.Type())
	duplicate.Elem().Set(value)
	duplicate.Elem().FieldByName("RowID").SetUint(0)
	duplicate.Elem().FieldByName("ID").SetString(uuid.NewString())
	if err := db.Create(duplicate.Interface()).Error; err == nil {
		t.Fatalf("新 UUID 绕过了授权关系唯一约束：%T", row)
	}
}
