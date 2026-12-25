package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"edo/internal/config"
)

func Open(ctx context.Context, cfg config.Database, logger *slog.Logger) (*gorm.DB, error) {
	if logger == nil {
		logger = slog.Default()
	}
	dialector, pool, err := makeDialector(cfg)
	if err != nil {
		logConnectionFailure(ctx, logger, "database_dialector", cfg.Driver, err)
		return nil, errors.New("数据库连接配置无效，请检查数据库设置")
	}
	return openWithDialector(ctx, cfg, logger, dialector, pool)
}

// PostgreSQL 的池由 EDO 创建；其他方言仍由 GORM 初始化，失败时统一释放。
func openWithDialector(ctx context.Context, cfg config.Database, logger *slog.Logger, dialector gorm.Dialector, pool *sql.DB) (db *gorm.DB, resultErr error) {
	defer func() {
		if resultErr == nil {
			return
		}
		if pool == nil && db != nil {
			pool, _ = db.DB()
		}
		if pool != nil {
			if err := pool.Close(); err != nil {
				logConnectionFailure(ctx, logger, "database_close_failed_open", cfg.Driver, err)
			}
		}
		db = nil
	}()
	gormLog := gormlogger.New(
		log.New(&logWriter{logger: logger}, "", 0),
		gormlogger.Config{
			SlowThreshold:             500 * time.Millisecond,
			LogLevel:                  gormlogger.Error,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true,
			Colorful:                  false,
		},
	)
	var err error
	ormConfig := &gorm.Config{Logger: gormLog, TranslateError: true, DisableAutomaticPing: true}
	if cfg.Driver == "postgres" {
		// pgx 按微秒写入时间，保证自动时间戳在写入和读回时生成相同的运行快照键。
		ormConfig.NowFunc = func() time.Time { return time.Now().Truncate(time.Microsecond) }
	}
	// 先设置连接池再做唯一一次有界 Ping，避免 GORM 使用 Background 连接。
	db, err = gorm.Open(dialector, ormConfig)
	if err != nil {
		logConnectionFailure(ctx, logger, "database_open", cfg.Driver, err)
		return db, errors.New("连接数据库失败，请检查数据库配置和服务状态")
	}
	if err := registerDepartmentScope(db); err != nil {
		logConnectionFailure(ctx, logger, "database_register_scope", cfg.Driver, err)
		return db, errors.New("数据库初始化失败，请检查服务日志")
	}

	sqlDB, err := db.DB()
	if err != nil {
		logConnectionFailure(ctx, logger, "database_pool", cfg.Driver, err)
		return db, errors.New("数据库连接池初始化失败，请检查服务日志")
	}
	pool = sqlDB
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(pingCtx); err != nil {
		logConnectionFailure(ctx, logger, "database_ping", cfg.Driver, err)
		return db, errors.New("数据库连接检查失败，请检查数据库配置和服务状态")
	}
	return db, nil
}

func Close(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func makeDialector(cfg config.Database) (gorm.Dialector, *sql.DB, error) {
	switch cfg.Driver {
	case "postgres":
		return postgresDialector(cfg.DSN)
	case "mysql":
		return mysqlDialector(cfg.DSN)
	default:
		return nil, nil, errors.New("不支持的数据库驱动")
	}
}

func logConnectionFailure(ctx context.Context, logger *slog.Logger, operation, driver string, err error) {
	if driver != "postgres" && driver != "mysql" {
		driver = "invalid"
	}
	// 驱动解析错误及其 cause 可能含完整 DSN；只记录原错误类型和安全分类。
	attributes := []any{"operation", operation, "driver", driver, "error_type", fmt.Sprintf("%T", err)}
	if cause := errors.Unwrap(err); cause != nil {
		attributes = append(attributes, "cause_type", fmt.Sprintf("%T", cause))
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) && len(postgresError.Code) == 5 && strings.Trim(postgresError.Code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") == "" {
		attributes = append(attributes, "sql_state", postgresError.Code)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		attributes = append(attributes, "reason", "deadline")
	} else if errors.Is(err, context.Canceled) {
		attributes = append(attributes, "reason", "canceled")
	}
	logger.ErrorContext(ctx, "数据库连接操作失败", attributes...)
}

type logWriter struct {
	logger *slog.Logger
}

func (w *logWriter) Write(data []byte) (int, error) {
	w.logger.Error("数据库操作失败", "detail", strings.TrimSpace(string(data)))
	return len(data), nil
}

var _ io.Writer = (*logWriter)(nil)
