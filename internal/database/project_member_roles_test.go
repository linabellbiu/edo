package database

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"edo/internal/config"
	"edo/internal/model"
)

// memberRoleLegacyProjectMember 复刻解耦前带 role_id 的项目成员表。
type memberRoleLegacyProjectMember struct {
	RowID     uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	ProjectID string `gorm:"column:project_id;not null;uniqueIndex:ux_project_member_identity,priority:1"`
	UserID    string `gorm:"column:user_id;not null;uniqueIndex:ux_project_member_identity,priority:2"`
	RoleID    string `gorm:"column:role_id;not null;index:idx_project_members_role_id"`
	CreatedAt time.Time
}

func (memberRoleLegacyProjectMember) TableName() string { return "project_members" }

func TestProjectMemberRoleMigrationMergesRolesAndDropsColumn(t *testing.T) {
	db, err := Open(t.Context(), config.Database{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "member-role-upgrade.db"), MaxOpenConns: 1, MaxIdleConns: 1}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)
	if err := db.AutoMigrate(&memberRoleLegacyProjectMember{}, &model.UserRole{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().HasIndex(&memberRoleLegacyProjectMember{}, "idx_project_members_role_id"); !err {
		t.Fatal("历史项目成员角色索引未建立")
	}
	now := time.Now().UTC()
	legacy := []memberRoleLegacyProjectMember{
		{ProjectID: "project-a", UserID: "user-a", RoleID: "role-x", CreatedAt: now},
		{ProjectID: "project-b", UserID: "user-a", RoleID: "role-x", CreatedAt: now},
		{ProjectID: "project-b", UserID: "user-b", RoleID: "role-y", CreatedAt: now},
		{ProjectID: "project-a", UserID: "user-c", RoleID: "", CreatedAt: now},
	}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	// 已经存在于用户角色里的绑定不能被重复写入。
	if err := db.Create(&model.UserRole{UserID: "user-a", RoleID: "role-x", CreatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	found := false
	for _, migration := range migrations {
		if migration.version == "202611300087" {
			found = true
			for range 2 {
				if err := migration.up(db); err != nil {
					t.Fatalf("项目成员角色合并迁移失败：%v", err)
				}
			}
		}
	}
	if !found {
		t.Fatal("项目成员角色合并迁移未登记")
	}
	if db.Migrator().HasColumn(&model.ProjectMember{}, "role_id") {
		t.Fatal("迁移后项目成员仍携带角色列")
	}
	var roles []struct{ UserID, RoleID string }
	if err := db.Table("user_roles").Select("user_id, role_id").Order("user_id, role_id").Scan(&roles).Error; err != nil {
		t.Fatal(err)
	}
	want := []struct{ UserID, RoleID string }{{"user-a", "role-x"}, {"user-b", "role-y"}}
	if len(roles) != len(want) {
		t.Fatalf("历史项目成员角色未完整合并到用户角色：%+v", roles)
	}
	for i := range want {
		if roles[i] != want[i] {
			t.Fatalf("合并后的用户角色不符合预期：%+v", roles)
		}
	}
	var members []struct{ ProjectID, UserID string }
	if err := db.Table("project_members").Select("project_id, user_id").Order("project_id, user_id").Scan(&members).Error; err != nil {
		t.Fatal(err)
	}
	if len(members) != len(legacy) {
		t.Fatalf("迁移改变了项目访问范围：%+v", members)
	}
}
