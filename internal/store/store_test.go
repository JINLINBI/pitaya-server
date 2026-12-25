package store

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func TestOpenMemoryRepos(t *testing.T) {
	s, err := OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	if s.DB == nil || s.Accounts == nil || s.Mailbox == nil || s.Friends == nil || s.Shop == nil || s.Parties == nil {
		t.Fatalf("nil fields: %+v", s)
	}

	ctx := context.Background()
	e := &account.Entity{Username: "alice", PasswordHash: "x", Status: 1}
	if err := s.Accounts.Create(ctx, e); err != nil {
		t.Fatalf("account create: %v", err)
	}
	got, err := s.Accounts.FindByUsername(ctx, "alice")
	if err != nil || got == nil || got.ID == 0 {
		t.Fatalf("find: %+v err=%v", got, err)
	}

	msg := &mailbox.Message{PlayerID: "1", Title: "t", Body: "b"}
	if err := s.Mailbox.Create(ctx, msg); err != nil {
		t.Fatalf("mailbox create: %v", err)
	}
	list, err := s.Mailbox.ListByPlayer(ctx, "1", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: len=%d err=%v", len(list), err)
	}

	fs := &friends.Friendship{PlayerID: "1", FriendID: "2", Status: friends.StatusPending}
	if err := s.Friends.Create(ctx, fs); err != nil {
		t.Fatalf("friends create: %v", err)
	}
	flist, err := s.Friends.ListForPlayer(ctx, "1", 10)
	if err != nil || len(flist) != 1 {
		t.Fatalf("friends list: len=%d err=%v", len(flist), err)
	}
}

func TestOpenSQLiteFile(t *testing.T) {
	path := t.TempDir() + "/pitaya.db"
	s, err := Open(db.Config{Driver: "sqlite", DSN: path})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()
	if err := s.Accounts.Create(ctx, &account.Entity{
		Username: "bob", PasswordHash: "h", Status: 1,
	}); err != nil {
		t.Fatalf("create: %v", err)
	}
	// 重新打开同一文件，数据应仍在。
	s2, err := Open(db.Config{Driver: "sqlite", DSN: path})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := s2.Accounts.FindByUsername(ctx, "bob")
	if err != nil || got == nil {
		t.Fatalf("find after reopen: %+v err=%v", got, err)
	}
}

func TestLegacyAutoMigrateSQLiteStillOpens(t *testing.T) {
	path := t.TempDir() + "/legacy.db"
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: path})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟本切片之前的 AutoMigrate 库：有业务表、无 schema_migrations、无附件列。
	legacy := `
CREATE TABLE IF NOT EXISTS accounts (
  id integer PRIMARY KEY AUTOINCREMENT,
  username text NOT NULL,
  password_hash text NOT NULL,
  status integer NOT NULL DEFAULT 1,
  created_at datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_username ON accounts(username);
CREATE TABLE IF NOT EXISTS mailbox_messages (
  id integer PRIMARY KEY AUTOINCREMENT,
  player_id text NOT NULL,
  title text NOT NULL,
  body text NOT NULL,
  read numeric NOT NULL DEFAULT false,
  created_at datetime
);
CREATE TABLE IF NOT EXISTS friends_friendships (
  id integer PRIMARY KEY AUTOINCREMENT,
  player_id text NOT NULL,
  friend_id text NOT NULL,
  status text NOT NULL DEFAULT 'pending',
  created_at datetime
);
CREATE TABLE IF NOT EXISTS inventory_stacks (
  id integer PRIMARY KEY AUTOINCREMENT,
  player_id text NOT NULL,
  item_id integer NOT NULL,
  quantity integer NOT NULL DEFAULT 0,
  updated_at datetime,
  created_at datetime
);`
	if err := gdb.Exec(legacy).Error; err != nil {
		t.Fatalf("legacy schema: %v", err)
	}
	if err := gdb.Exec(`INSERT INTO accounts (username, password_hash, status) VALUES ('carol', 'hash', 1)`).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()

	s, err := Open(db.Config{Driver: "sqlite", DSN: path})
	if err != nil {
		t.Fatalf("open after legacy: %v", err)
	}
	got, err := s.Accounts.FindByUsername(context.Background(), "carol")
	if err != nil || got == nil {
		t.Fatalf("legacy row: %+v err=%v", got, err)
	}
	if !s.DB.Migrator().HasColumn("mailbox_messages", "attach_item_id") {
		t.Fatal("002 should add attach_item_id on legacy sqlite")
	}
	if !s.DB.Migrator().HasTable("shop_wallets") {
		t.Fatal("003 should add shop_wallets on legacy sqlite")
	}
	if !s.DB.Migrator().HasTable("room_invites") {
		t.Fatal("004 should add room_invites on legacy sqlite")
	}
	if !s.DB.Migrator().HasTable("parties") {
		t.Fatal("005 should add parties on legacy sqlite")
	}
}

func TestV1SQLiteGainsAttachColumns(t *testing.T) {
	path := t.TempDir() + "/v1.db"
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: path})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("migrate/sql/sqlite/001_init.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range strings.Split(string(raw), ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if err := gdb.Exec(stmt).Error; err != nil {
			t.Fatalf("001 stmt %q: %v", stmt, err)
		}
	}
	if err := gdb.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
  version INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  applied_at DATETIME NOT NULL
)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec(`INSERT INTO schema_migrations (version, name, applied_at) VALUES (1, 'init', '2026-01-01 00:00:00')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec(`INSERT INTO mailbox_messages (player_id, title, body, read) VALUES ('1', 't', 'b', 0)`).Error; err != nil {
		t.Fatal(err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()

	s, err := Open(db.Config{Driver: "sqlite", DSN: path})
	if err != nil {
		t.Fatalf("open v1: %v", err)
	}
	if !s.DB.Migrator().HasColumn("mailbox_messages", "attach_item_id") {
		t.Fatal("002 should add attach columns")
	}
	if !s.DB.Migrator().HasTable("shop_wallets") {
		t.Fatal("003 should add shop tables on v1 sqlite")
	}
	if !s.DB.Migrator().HasTable("room_invites") {
		t.Fatal("004 should add room_invites on v1 sqlite")
	}
	if !s.DB.Migrator().HasTable("parties") {
		t.Fatal("005 should add parties on v1 sqlite")
	}
	list, err := s.Mailbox.ListByPlayer(context.Background(), "1", 10)
	if err != nil || len(list) != 1 || list[0].AttachItemID != 0 {
		t.Fatalf("existing mail: %+v err=%v", list, err)
	}
}

func TestModelsIncludesAccountMailboxFriends(t *testing.T) {
	models := Models()
	if len(models) < 3 {
		t.Fatalf("want at least account+mailbox+friends models, got %d", len(models))
	}
}
