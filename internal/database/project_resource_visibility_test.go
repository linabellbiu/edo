package database

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"gorm.io/gorm"

	"edo/internal/config"
)

type visibilityRepository struct {
	ID           string `gorm:"column:uuid;primaryKey"`
	Name         string
	ProjectID    string
	DepartmentID string
}

func (visibilityRepository) TableName() string { return "git_repositories" }

type visibilityApplication struct {
	ID           string `gorm:"column:uuid;primaryKey"`
	Name         string
	RepositoryID string
	Repository   visibilityRepository `gorm:"foreignKey:RepositoryID;references:ID"`
	ProjectID    string
	DepartmentID string
}

func (visibilityApplication) TableName() string { return "applications" }

type visibilityExclusion struct {
	ID           string `gorm:"column:uuid;primaryKey"`
	ProjectID    string
	ResourceKind string
	ResourceID   string
	IsRemoved    bool
}

func (visibilityExclusion) TableName() string { return "project_resource_exclusions" }

func visibilityDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(t.Context(), config.Database{Driver: "sqlite", DSN: ":memory:", MaxOpenConns: 1, MaxIdleConns: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Close(db) })
	if err := db.AutoMigrate(&visibilityRepository{}, &visibilityApplication{}, &visibilityExclusion{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&visibilityRepository{ID: "repo-a", Name: "原项目仓库", ProjectID: "project-a", DepartmentID: "department-a"},
		&visibilityApplication{ID: "app-removed", Name: "已移除访问", RepositoryID: "repo-a", ProjectID: "project-a", DepartmentID: "department-a"},
		&visibilityApplication{ID: "app-visible", Name: "保留访问", RepositoryID: "repo-a", ProjectID: "project-a", DepartmentID: "department-a"},
		&visibilityApplication{ID: "app-foreign", Name: "其他项目", RepositoryID: "repo-a", ProjectID: "project-b", DepartmentID: "department-b"},
		&visibilityExclusion{ID: "excluded-app", ProjectID: "project-a", ResourceKind: "application", ResourceID: "app-removed", IsRemoved: true},
		&visibilityExclusion{ID: "restored-app", ProjectID: "project-a", ResourceKind: "application", ResourceID: "app-visible", IsRemoved: false},
		&visibilityExclusion{ID: "excluded-repo", ProjectID: "project-a", ResourceKind: "repository", ResourceID: "repo-a", IsRemoved: true},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func visibilityContext() context.Context {
	return WithDepartmentScope(context.Background(), DepartmentScope{UserID: "actor-a", ProjectID: "project-a", DepartmentID: "department-a"})
}

func TestProjectResourceVisibilityFiltersOnlyMarkedReads(t *testing.T) {
	db := visibilityDatabase(t)
	owner := visibilityContext()
	ctx := WithProjectResourceVisibility(owner, ProjectResourceVisibility{ProjectID: "project-a", Kind: "application", Table: "applications"})
	var listed []visibilityApplication
	if err := db.WithContext(ctx).Order("uuid").Find(&listed).Error; err != nil || len(listed) != 1 || listed[0].ID != "app-visible" {
		t.Fatalf("普通展示应隐藏已移除资源，保留恢复关联的资源和原项目范围: %+v err=%v", listed, err)
	}
	var count int64
	if err := db.WithContext(ctx).Model(&visibilityApplication{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("分页总数必须使用相同关联范围: count=%d err=%v", count, err)
	}
	var removed visibilityApplication
	if err := db.WithContext(ctx).First(&removed, "uuid = ?", "app-removed").Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("根资源详情不得重新暴露已移除关联: %v", err)
	}
	if err := db.WithContext(owner).First(&removed, "uuid = ?", "app-removed").Error; err != nil || removed.ProjectID != "project-a" || removed.DepartmentID != "department-a" {
		t.Fatalf("后台依赖读取和物理归属必须保留: %+v err=%v", removed, err)
	}
	updated := db.WithContext(ctx).Model(&visibilityApplication{}).Where("uuid = ?", "app-removed").Update("name", "已有构建继续更新原资源")
	if updated.Error != nil || updated.RowsAffected != 1 {
		t.Fatalf("展示过滤不能冒充写入或执行权限: rows=%d err=%v", updated.RowsAffected, updated.Error)
	}
	foreign := db.WithContext(ctx).Model(&visibilityApplication{}).Where("uuid = ?", "app-foreign").Update("name", "禁止跨项目")
	if foreign.Error != nil || foreign.RowsAffected != 0 {
		t.Fatalf("不得放宽原部门和项目写入隔离: rows=%d err=%v", foreign.RowsAffected, foreign.Error)
	}
}

func TestProjectResourceVisibilityKeepsPreloadsAndQueryClonesIndependent(t *testing.T) {
	db := visibilityDatabase(t)
	owner := visibilityContext()
	ctx := WithProjectResourceVisibility(owner, ProjectResourceVisibility{ProjectID: "project-a", Kind: "application", Table: "applications"})
	var visible visibilityApplication
	if err := db.WithContext(ctx).Preload("Repository").First(&visible, "uuid = ?", "app-visible").Error; err != nil || visible.Repository.ID != "repo-a" {
		t.Fatalf("已授权应用的依赖预加载不能按仓库独立展示关联裁剪: %+v err=%v", visible, err)
	}
	var repository visibilityRepository
	if err := db.WithContext(ctx).First(&repository, "uuid = ?", "repo-a").Error; err != nil {
		t.Fatalf("标记只适用于准确根模型: %v", err)
	}
	marked := db.WithContext(ctx).Session(&gorm.Session{NewDB: true})
	var markedRows []visibilityApplication
	if err := marked.Find(&markedRows).Error; err != nil || len(markedRows) != 1 {
		t.Fatalf("NewDB 克隆仍须保留当前读取关联范围: %+v err=%v", markedRows, err)
	}
	for _, unmarked := range []context.Context{owner, WithoutProjectResourceVisibility(ctx)} {
		var rows []visibilityApplication
		if err := db.WithContext(unmarked).Find(&rows).Error; err != nil || len(rows) != 2 {
			t.Fatalf("独立后台或显式清除标记不得继承其他查询过滤: %+v err=%v", rows, err)
		}
	}
	otherProject := WithProjectResourceVisibility(owner, ProjectResourceVisibility{ProjectID: "project-b", Kind: "application", Table: "applications"})
	var otherRows []visibilityApplication
	if err := db.WithContext(otherProject).Find(&otherRows).Error; err != nil || len(otherRows) != 2 {
		t.Fatalf("同一资源在其他访问项目的关联必须独立: %+v err=%v", otherRows, err)
	}
	var aliased []visibilityApplication
	if err := db.WithContext(ctx).Table("applications AS listed").Find(&aliased).Error; err != nil || len(aliased) != 1 || aliased[0].ID != "app-visible" {
		t.Fatalf("别名查询应使用当前表的关联列: %+v err=%v", aliased, err)
	}
}

func TestProjectResourceVisibilityRestrictsBodyReferencesWithoutChangingGrantedApplicationReads(t *testing.T) {
	db := visibilityDatabase(t)
	tables := map[string]string{"applications": "application", "git_repositories": "repository"}
	ctx := WithProjectResourceVisibility(visibilityContext(), ProjectResourceVisibility{ProjectID: "project-a", Tables: tables})
	// 调用方后续改变目录，或读取标记后改变返回值，都不能改写进行中的授权范围。
	tables["git_repositories"] = "another-kind"
	current, exists := ProjectResourceVisibilityFromContext(ctx)
	if !exists {
		t.Fatal("多资源目录标记丢失")
	}
	delete(current.Tables, "git_repositories")
	var selectedRepository visibilityRepository
	if err := db.WithContext(ctx).First(&selectedRepository, "uuid = ?", "repo-a").Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("普通业务请求不能通过正文编号重新选择已移除关联的仓库: %v", err)
	}
	var visibleApplication visibilityApplication
	if err := db.WithContext(ctx).Preload("Repository").First(&visibleApplication, "uuid = ?", "app-visible").Error; err != nil || visibleApplication.Repository.ID != "" {
		t.Fatalf("普通未授权依赖查询也必须遵守独立资源关联范围: %+v err=%v", visibleApplication, err)
	}
	granted := WithoutProjectResourceVisibility(ctx)
	if err := db.WithContext(granted).Preload("Repository").First(&visibleApplication, "uuid = ?", "app-visible").Error; err != nil || visibleApplication.Repository.ID != "repo-a" {
		t.Fatalf("已独立授权的应用执行仍能读取其原仓库引用: %+v err=%v", visibleApplication, err)
	}
}

func TestProjectResourceVisibilityUsesDialectIdentifiersAndBoundValues(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(driver, func(t *testing.T) {
			pool, mock, dialect := mockConnectionDialect(t, driver)
			t.Cleanup(func() { _ = pool.Close() })
			db, err := gorm.Open(dialect, &gorm.Config{DisableAutomaticPing: true, DryRun: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := registerProjectResourceVisibility(db); err != nil {
				t.Fatal(err)
			}
			ctx := WithProjectResourceVisibility(t.Context(), ProjectResourceVisibility{ProjectID: "current-project", Kind: "application", Table: "applications"})
			query := db.WithContext(ctx).Table("applications AS listed").Find(&[]visibilityApplication{})
			if query.Error != nil {
				t.Fatal(query.Error)
			}
			quote := "`"
			if driver == "postgres" {
				quote = `"`
			}
			if !strings.Contains(query.Statement.SQL.String(), quote+"listed"+quote+"."+quote+"uuid"+quote) || !strings.Contains(query.Statement.SQL.String(), "NOT EXISTS") {
				t.Fatalf("关联列应复用方言引用，不能拼接错误别名: %s", query.Statement.SQL.String())
			}
			if !reflect.DeepEqual(query.Statement.Vars, []any{"current-project", "application", true}) {
				t.Fatalf("关联数据须使用绑定参数: %#v", query.Statement.Vars)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
