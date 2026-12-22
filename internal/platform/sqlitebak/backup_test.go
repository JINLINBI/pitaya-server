package sqlitebak

import (
	"path/filepath"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func TestBackupAndRestore(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "pitaya.db")
	bak := filepath.Join(dir, "pitaya.bak.db")
	dst := filepath.Join(dir, "restored.db")

	s, err := store.Open(db.Config{Driver: "sqlite", DSN: src})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Exec(`INSERT INTO accounts (username, password_hash, status) VALUES ('dana', 'h', 1)`).Error; err != nil {
		t.Fatal(err)
	}

	if err := Backup(src, bak); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if err := Restore(bak, dst, false); err != nil {
		t.Fatalf("restore: %v", err)
	}
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: dst})
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := gdb.Raw(`SELECT username FROM accounts WHERE username = 'dana'`).Scan(&name).Error; err != nil {
		t.Fatal(err)
	}
	if name != "dana" {
		t.Fatalf("restored username=%q", name)
	}
}
