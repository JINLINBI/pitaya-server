package db

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/JINLINBI/pitaya-server/internal/platform/env"
	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Config 数据库连接参数（与 env.Settings 解耦，便于单测注入）。
type Config struct {
	Driver string
	DSN    string
}

// ConfigFromEnv 从运行时 Settings 提取连接配置。
func ConfigFromEnv(s env.Settings) Config {
	return Config{
		Driver: s.DatabaseDriver,
		DSN:    s.DatabaseDSN,
	}
}

var memSeq uint64

// Open 按 Config 打开 GORM；不执行迁移（由调用方 Migrate 或 store.Open）。
func Open(cfg Config) (*gorm.DB, error) {
	dialector, err := dialectorFor(cfg)
	if err != nil {
		return nil, err
	}
	gdb, err := gorm.Open(dialector, &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		return nil, fmt.Errorf("gorm open: %w", err)
	}
	return gdb, nil
}

// OpenMemory 打开独立内存 SQLite（单测用；每次调用互不共享）。
func OpenMemory() (*gorm.DB, error) {
	n := atomic.AddUint64(&memSeq, 1)
	return Open(Config{
		Driver: "sqlite",
		DSN:    fmt.Sprintf("file:pitaya-mem-%d?mode=memory&cache=shared", n),
	})
}

// Migrate 对给定模型执行 AutoMigrate；models 为空时为 no-op。
// 仅供领域单测给单表建结构。进程启动请走 store 的版本化迁移。
func Migrate(gdb *gorm.DB, models ...any) error {
	if gdb == nil {
		return fmt.Errorf("migrate: nil db")
	}
	if len(models) == 0 {
		return nil
	}
	if err := gdb.AutoMigrate(models...); err != nil {
		return fmt.Errorf("auto migrate: %w", err)
	}
	return nil
}

func dialectorFor(cfg Config) (gorm.Dialector, error) {
	driver := strings.ToLower(strings.TrimSpace(cfg.Driver))
	dsn := cfg.DSN
	switch driver {
	case "sqlite":
		return sqlite.Open(dsn), nil
	case "postgres", "postgresql":
		return postgres.Open(dsn), nil
	case "mysql":
		return mysql.Open(dsn), nil
	default:
		return nil, fmt.Errorf("unsupported DATABASE_DRIVER %q", cfg.Driver)
	}
}
