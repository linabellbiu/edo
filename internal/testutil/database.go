// Package testutil 提供测试夹具；生产服务不得依赖本包。
package testutil

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"

	"gorm.io/gorm"

	"edo/internal/config"
	"edo/internal/database"
	"edo/internal/testpg"
)

// NewDatabase 按测试驱动为每个用例创建独立数据库，保留生产连接配置和权限回调。
// 仅用于业务集成测试；迁移测试必须继续从空库执行，不得使用此模板。
func NewDatabase(t testing.TB) *gorm.DB {
	t.Helper()
	db, err := OpenDatabase(t)
	if err != nil {
		t.Fatalf("创建业务测试数据库失败: %v", err)
	}
	return db
}

// OpenDatabase 供需要保留初始化错误分支的集成夹具使用；不读取生产数据库连接。
func OpenDatabase(t testing.TB) (*gorm.DB, error) {
	t.Helper()
	return openDatabase(t, true)
}

func openDatabase(t testing.TB, migrate bool) (*gorm.DB, error) {
	t.Helper()
	switch driver := os.Getenv("EDO_TEST_BUSINESS_DRIVER"); driver {
	case "", "postgres":
		return openPostgresFixture(t, migrate)
	case "mysql":
		return openMySQLFixture(t, migrate)
	default:
		return nil, fmt.Errorf("业务测试数据库驱动无效: %s", driver)
	}
}

// NewEmptyDatabase 为导入源、预检等自行建表的用例提供空库。
func NewEmptyDatabase(t testing.TB) *gorm.DB {
	t.Helper()
	db, err := openDatabase(t, false)
	if err != nil {
		t.Fatalf("创建空测试数据库失败: %v", err)
	}
	return db
}

func openPostgresFixture(t testing.TB, migrate bool) (*gorm.DB, error) {
	t.Helper()
	template := migrate && os.Getenv("EDO_TEST_POSTGRES_TEMPLATE") == "edo_test_template"
	dsn, err := testpg.New(t, template)
	if err != nil {
		return nil, err
	}
	cfg := config.Database{Driver: "postgres", DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 2}
	db, err := database.Open(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() {
		if err := database.Close(db); err != nil {
			t.Errorf("关闭 PostgreSQL 测试库失败: %v", err)
		}
	})
	if migrate && !template {
		if err := database.Migrate(context.Background(), db); err != nil {
			return nil, err
		}
	}
	return db.Set("edo_test_database_config", cfg).Session(&gorm.Session{}), nil
}

// DatabaseConfig 返回当前用例的独立连接配置。
func DatabaseConfig(t testing.TB, db *gorm.DB) config.Database {
	t.Helper()
	value, ok := db.Get("edo_test_database_config")
	if !ok {
		t.Fatal("测试数据库缺少隔离连接配置")
	}
	return value.(config.Database)
}

// ReopenDatabase 用独立连接池访问本用例的同一个数据库，不读取外部业务连接。
func ReopenDatabase(t testing.TB, db *gorm.DB) *gorm.DB {
	t.Helper()
	cfg := DatabaseConfig(t, db)
	other, err := database.Open(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("重开独立测试连接失败: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(other); err != nil {
			t.Errorf("关闭独立测试连接失败: %v", err)
		}
	})
	return other
}
