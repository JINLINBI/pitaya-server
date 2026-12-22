package sqlitebak

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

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

func TestRestoreRemovesWALSidecar(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "live.db")
	bak := filepath.Join(dir, "pitaya.bak.db")
	dst := filepath.Join(dir, "pitaya.db")

	liveStore, err := store.Open(db.Config{Driver: "sqlite", DSN: live})
	if err != nil {
		t.Fatal(err)
	}
	if err := liveStore.DB.Exec(`INSERT INTO accounts (username, password_hash, status) VALUES ('dana', 'h', 1)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := Backup(live, bak); err != nil {
		t.Fatalf("backup: %v", err)
	}

	dstStore, err := store.Open(db.Config{Driver: "sqlite", DSN: dst})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := dstStore.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	if err := dstStore.DB.Exec(`INSERT INTO accounts (username, password_hash, status) VALUES ('stale', 'h', 1)`).Error; err != nil {
		t.Fatal(err)
	}
	walCopy := filepath.Join(dir, "copied.wal")
	shmCopy := filepath.Join(dir, "copied.shm")
	copyFile(t, dst+"-wal", walCopy)
	copyFile(t, dst+"-shm", shmCopy)
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	copyFile(t, walCopy, dst+"-wal")
	copyFile(t, shmCopy, dst+"-shm")
	if _, err := os.Stat(dst + "-wal"); err != nil {
		t.Fatalf("expected leftover WAL sidecar: %v", err)
	}

	if err := Restore(bak, dst, true); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, err := os.Stat(dst + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("WAL sidecar should be gone after restore, err=%v", err)
	}

	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: dst})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := gdb.Raw(`SELECT username FROM accounts ORDER BY id`).Scan(&names).Error; err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != "dana" {
		t.Fatalf("restored rows=%v, want [dana]", names)
	}
}

func TestRestoreRejectsOpenWriter(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "live.db")
	bak := filepath.Join(dir, "bak.db")
	dst := filepath.Join(dir, "pitaya.db")

	s, err := store.Open(db.Config{Driver: "sqlite", DSN: live})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Exec(`INSERT INTO accounts (username, password_hash, status) VALUES ('dana', 'h', 1)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := Backup(live, bak); err != nil {
		t.Fatal(err)
	}
	dstStore, err := store.Open(db.Config{Driver: "sqlite", DSN: dst})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := dstStore.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldSQLite$", "-test.count=1")
	cmd.Env = append(os.Environ(), "HOLD_SQLITE="+dst)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(dst + "-wal"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := Restore(bak, dst, true); err == nil {
		t.Fatal("restore should fail while destination is open")
	}
}

func TestHelperHoldSQLite(t *testing.T) {
	dst := os.Getenv("HOLD_SQLITE")
	if dst == "" {
		t.Skip()
	}
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: dst})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if _, err := sqlDB.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(8 * time.Second)
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
