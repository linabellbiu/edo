package database

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"edo/internal/model"
)

// 复现升级前的个人令牌表，避免新模型自动建好列和索引而掩盖迁移遗漏。
type personalCredentialBeforeScopes struct {
	RowID            uint64 `gorm:"column:id;primaryKey;autoIncrement"`
	ID               string `gorm:"column:uuid;type:varchar(36);not null;uniqueIndex"`
	UserID           string `gorm:"type:varchar(36);not null;index;uniqueIndex:idx_git_credentials_user_name,priority:1"`
	Name             string `gorm:"type:varchar(128);not null;uniqueIndex:idx_git_credentials_user_name,priority:2"`
	Provider         string `gorm:"type:varchar(16);not null;index"`
	AuthType         string `gorm:"type:varchar(16);not null"`
	Username         string `gorm:"type:varchar(255);not null;default:''"`
	SecretCiphertext string `gorm:"type:text;not null"`
	SecretHint       string `gorm:"type:varchar(16);not null;default:''"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (personalCredentialBeforeScopes) TableName() string { return "git_credentials" }

func TestGitCredentialScopeMigration(t *testing.T) {
	db := identityTestDatabase(t)
	if err := db.AutoMigrate(&personalCredentialBeforeScopes{}); err != nil {
		t.Fatal(err)
	}
	then := time.Now().UTC().Truncate(time.Second)
	for _, user := range []string{"alice", "bob"} {
		old := personalCredentialBeforeScopes{
			ID: "token-" + user, UserID: user, Name: "deploy", Provider: "github",
			AuthType: "token", SecretCiphertext: "cipher-" + user, SecretHint: "hint",
			CreatedAt: then, UpdatedAt: then,
		}
		if err := db.Create(&old).Error; err != nil {
			t.Fatal(err)
		}
	}
	if db.Migrator().HasColumn(&model.GitCredential{}, "ProjectID") {
		t.Fatal("迁移前已存在项目列")
	}
	var upgrade func(*gorm.DB) error
	for _, step := range migrations {
		if step.version == "202612120092" {
			upgrade = step.up
			break
		}
	}
	if upgrade == nil {
		t.Fatal("未注册令牌范围迁移")
	}
	for range 2 {
		if err := db.Transaction(upgrade); err != nil {
			t.Fatal(err)
		}
	}
	if db.Migrator().HasIndex(&model.GitCredential{}, "idx_git_credentials_user_name") ||
		!db.Migrator().HasIndex(&model.GitCredential{}, "ux_git_credentials_scope_name") {
		t.Fatal("未完成令牌唯一约束切换")
	}
	var credentials []model.GitCredential
	if err := db.Order("id").Find(&credentials).Error; err != nil || len(credentials) != 2 {
		t.Fatalf("旧令牌数量异常：%d %v", len(credentials), err)
	}
	for i, user := range []string{"alice", "bob"} {
		cred := credentials[i]
		if cred.ID != "token-"+user || cred.UserID != user || cred.ProjectID != "" || cred.Scope() != model.GitCredentialPersonal ||
			cred.Name != "deploy" || cred.SecretCiphertext != "cipher-"+user || cred.SecretHint != "hint" ||
			!cred.CreatedAt.Equal(then) || !cred.UpdatedAt.Equal(then) {
			t.Fatalf("升级改变了用户 %s 的凭据", user)
		}
	}
	add := func(id, project, user string, want error) {
		t.Helper()
		row := model.GitCredential{ID: id, ProjectID: project, UserID: user, Name: "deploy"}
		if err := db.Create(&row).Error; !errors.Is(err, want) {
			t.Fatalf("令牌重名规则错误，项目 %q，用户 %q，预期 %v，实际 %v", project, user, want, err)
		}
	}
	add("project-a", "project-a", "alice", nil)
	add("project-b", "project-b", "alice", nil)
	add("duplicate-a", "project-a", "bob", gorm.ErrDuplicatedKey)
	add("duplicate-user", "", "alice", gorm.ErrDuplicatedKey)
}
