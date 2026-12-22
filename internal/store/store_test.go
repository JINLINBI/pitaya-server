package store

import (
	"context"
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
	if s.DB == nil || s.Accounts == nil || s.Mailbox == nil || s.Friends == nil {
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
	if err := db.Migrate(gdb, Models()...); err != nil {
		t.Fatalf("legacy automigrate: %v", err)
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
}

func TestModelsIncludesAccountMailboxFriends(t *testing.T) {
	models := Models()
	if len(models) < 3 {
		t.Fatalf("want at least account+mailbox+friends models, got %d", len(models))
	}
}
