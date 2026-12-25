package migrate

import (
	"path/filepath"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func TestNormalizeDriver(t *testing.T) {
	got, err := NormalizeDriver("PostgreSQL")
	if err != nil || got != "postgres" {
		t.Fatalf("postgres: %s %v", got, err)
	}
	if _, err := NormalizeDriver("oracle"); err == nil {
		t.Fatal("want error")
	}
}

func TestUpDownSQLite(t *testing.T) {
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "m.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Up(gdb, "sqlite"); err != nil {
		t.Fatalf("up: %v", err)
	}
	st, err := Status(gdb)
	if err != nil || len(st) != 3 || st[0].Version != 1 || st[1].Version != 2 || st[2].Version != 3 {
		t.Fatalf("status: %+v err=%v", st, err)
	}
	if !gdb.Migrator().HasTable("accounts") {
		t.Fatal("accounts missing")
	}
	if !gdb.Migrator().HasColumn("mailbox_messages", "attach_item_id") {
		t.Fatal("attach_item_id missing")
	}
	if !gdb.Migrator().HasTable("shop_wallets") {
		t.Fatal("shop_wallets missing")
	}
	if err := Up(gdb, "sqlite"); err != nil {
		t.Fatalf("second up: %v", err)
	}
	if err := Down(gdb, "sqlite", 1); err != nil {
		t.Fatalf("down shop: %v", err)
	}
	if gdb.Migrator().HasTable("shop_wallets") {
		t.Fatal("shop_wallets should be dropped")
	}
	if !gdb.Migrator().HasColumn("mailbox_messages", "attach_item_id") {
		t.Fatal("attach_item_id should remain after 003 down")
	}
	if err := Down(gdb, "sqlite", 1); err != nil {
		t.Fatalf("down attach: %v", err)
	}
	if !gdb.Migrator().HasTable("accounts") {
		t.Fatal("accounts should remain after 002 down")
	}
	if gdb.Migrator().HasColumn("mailbox_messages", "attach_item_id") {
		t.Fatal("attach_item_id should be dropped")
	}
	if err := Down(gdb, "sqlite", 1); err != nil {
		t.Fatalf("down init: %v", err)
	}
	if gdb.Migrator().HasTable("accounts") {
		t.Fatal("accounts should be dropped")
	}
	st, err = Status(gdb)
	if err != nil || len(st) != 0 {
		t.Fatalf("status after down: %+v err=%v", st, err)
	}
}

func TestLoadAllDialects(t *testing.T) {
	for _, dir := range []string{"sqlite", "postgres", "mysql"} {
		migs, err := load(dir)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if len(migs) < 3 || migs[0].Version != 1 || migs[1].Version != 2 || migs[2].Version != 3 ||
			migs[0].Up == "" || migs[2].Down == "" {
			t.Fatalf("%s migrations: %+v", dir, migs)
		}
	}
}

func TestSplitSQL(t *testing.T) {
	got := splitSQL("-- c\nCREATE TABLE t (id INT);\nCREATE INDEX i ON t(id);\n")
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}
