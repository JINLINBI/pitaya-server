package store

import (
	"fmt"

	"github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"gorm.io/gorm"
)

// Store 已打开并迁移的数据库与领域仓储。
// bootstrap 用它装配 domain.Service；平台层不直接拼仓储。
type Store struct {
	DB       *gorm.DB
	Accounts *account.Repository
	Mailbox  *mailbox.Repository
	Friends  *friends.Repository
}

// Models 本应用 AutoMigrate 实体清单。新表在此追加，勿在 platform/db 硬编码。
func Models() []any {
	return []any{
		&account.Entity{},
		&mailbox.Message{},
		&friends.Friendship{},
	}
}

// Open 打开连接、迁移 Models，并构造仓储。
func Open(cfg db.Config) (*Store, error) {
	gdb, err := db.Open(cfg)
	if err != nil {
		return nil, err
	}
	return fromDB(gdb)
}

// OpenMemory 打开独立内存 SQLite 并完成迁移（单测 / 轻量冒烟）。
func OpenMemory() (*Store, error) {
	gdb, err := db.OpenMemory()
	if err != nil {
		return nil, err
	}
	return fromDB(gdb)
}

func fromDB(gdb *gorm.DB) (*Store, error) {
	if err := db.Migrate(gdb, Models()...); err != nil {
		return nil, fmt.Errorf("store migrate: %w", err)
	}
	return &Store{
		DB:       gdb,
		Accounts: account.NewRepository(gdb),
		Mailbox:  mailbox.NewRepository(gdb),
		Friends:  friends.NewRepository(gdb),
	}, nil
}
