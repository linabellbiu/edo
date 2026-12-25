// Package testpg 为迁移和业务测试创建互不共享的 PostgreSQL 数据库。
package testpg

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Empty 从空库开始，迁移测试不能套用已有表结构。
func Empty(t testing.TB) string {
	t.Helper()
	dsn, err := New(t, false)
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

// New 仅接受专用管理连接，清理时只删除本次创建成功的随机库。
func New(t testing.TB, template bool) (string, error) {
	t.Helper()
	raw := os.Getenv("EDO_TEST_POSTGRES_ADMIN_DSN")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Path != "/postgres" || u.RawPath != "" || u.Fragment != "" {
		return "", errors.New("请将 EDO_TEST_POSTGRES_ADMIN_DSN 设置为独立测试实例的 postgres 管理库连接 URI")
	}
	cfg, err := pgx.ParseConfig(raw)
	if err != nil || cfg.Database != "postgres" || u.Query().Has("database") || u.Query().Has("dbname") {
		return "", errors.New("测试管理连接无效或指定了其他数据库")
	}
	name := "edo_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	id := pgx.Identifier{name}.Sanitize()
	create := "CREATE DATABASE " + id + " TEMPLATE template0"
	if template {
		create = "CREATE DATABASE " + id + " TEMPLATE edo_test_template"
	}
	exec := func(stmt string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return errors.New("无法连接 PostgreSQL 测试管理库")
		}
		defer conn.Close(ctx)
		_, err = conn.Exec(ctx, stmt)
		return err
	}
	if err := exec(create); err != nil {
		return "", err
	}
	t.Cleanup(func() {
		if err := exec("DROP DATABASE " + id); err != nil {
			t.Errorf("清理 PostgreSQL 测试库失败: %v", err)
		}
	})
	u.Path = "/" + name
	return u.String(), nil
}
