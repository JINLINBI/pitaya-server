package store

import (
	"fmt"

	"github.com/JINLINBI/pitaya-server/internal/domain/account"
	// scaffold:domain-imports:begin
	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/domain/party"
	"github.com/JINLINBI/pitaya-server/internal/domain/roominvite"
	"github.com/JINLINBI/pitaya-server/internal/domain/shop"
	// scaffold:domain-imports:end
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"github.com/JINLINBI/pitaya-server/internal/store/migrate"
	"gorm.io/gorm"
)

// Store 已打开并迁移的数据库与领域仓储。
// bootstrap 用它装配 domain.Service；平台层不直接拼仓储。
type Store struct {
	DB       *gorm.DB
	Accounts *account.Repository
	// scaffold:repo-fields:begin
	Mailbox     *mailbox.Repository
	Friends     *friends.Repository
	Inventory   *inventory.Repository
	Shop        *shop.Repository
	RoomInvites *roominvite.Repository
	Parties     *party.Repository
	// scaffold:repo-fields:end
}

// Models 本应用实体清单（对照迁移 SQL；启动不再 AutoMigrate）。
// 新表须同时追加 Models 与 internal/store/migrate/sql/* 迁移文件。
// 脚手架会改 scaffold:* 标记块；也可用 make new-service NAME=... 自动挂载。
func Models() []any {
	return []any{
		&account.Entity{},
		// scaffold:models:begin
		&mailbox.Message{},
		&friends.Friendship{},
		&inventory.Stack{},
		&shop.Wallet{},
		&shop.StockSold{},
		&shop.Purchase{},
		&roominvite.Invite{},
		&party.Party{},
		&party.Member{},
		&party.Invite{},
		// scaffold:models:end
	}
}

// Open 打开连接、应用版本化迁移，并构造仓储。
func Open(cfg db.Config) (*Store, error) {
	gdb, err := db.Open(cfg)
	if err != nil {
		return nil, err
	}
	return fromDB(gdb, cfg.Driver)
}

// OpenMemory 打开独立内存 SQLite 并完成迁移（单测 / 轻量冒烟）。
func OpenMemory() (*Store, error) {
	gdb, err := db.OpenMemory()
	if err != nil {
		return nil, err
	}
	return fromDB(gdb, "sqlite")
}

func fromDB(gdb *gorm.DB, driver string) (*Store, error) {
	if err := migrate.Up(gdb, driver); err != nil {
		return nil, fmt.Errorf("store migrate: %w", err)
	}
	return &Store{
		DB:       gdb,
		Accounts: account.NewRepository(gdb),
		// scaffold:repos:begin
		Mailbox:     mailbox.NewRepository(gdb),
		Friends:     friends.NewRepository(gdb),
		Inventory:   inventory.NewRepository(gdb),
		Shop:        shop.NewRepository(gdb),
		RoomInvites: roominvite.NewRepository(gdb),
		Parties:     party.NewRepository(gdb),
		// scaffold:repos:end
	}, nil
}
