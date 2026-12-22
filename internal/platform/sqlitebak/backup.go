// Package sqlitebak 提供 SQLite 在线备份与文件恢复。
package sqlitebak

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

// Backup 用 VACUUM INTO 写出一致性副本（源库可仍在使用）。
func Backup(src, dst string) error {
	src = strings.TrimSpace(src)
	dst = strings.TrimSpace(dst)
	if src == "" || dst == "" {
		return fmt.Errorf("backup: src and dst required")
	}
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("backup src: %w", err)
	}
	if dir := filepath.Dir(dst); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("backup dst dir: %w", err)
		}
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("backup dst already exists: %s", dst)
	}
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: src})
	if err != nil {
		return err
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	if err := gdb.Exec("VACUUM INTO ?", dst).Error; err != nil {
		return fmt.Errorf("vacuum into: %w", err)
	}
	return nil
}

// sidecarSuffixes 是 SQLite 在 WAL / rollback journal 模式下的旁路文件。
var sidecarSuffixes = []string{"-wal", "-shm", "-journal"}

// Restore 把备份文件复制回目标路径。调用方须先停写该库的进程。
// 覆盖前会确认目标未被占用，并删除目标旁的 -wal / -shm / -journal，避免旧 WAL 回放。
func Restore(src, dst string, force bool) error {
	src = strings.TrimSpace(src)
	dst = strings.TrimSpace(dst)
	if src == "" || dst == "" {
		return fmt.Errorf("restore: src and dst required")
	}
	if err := pingSQLite(src); err != nil {
		return fmt.Errorf("restore src: %w", err)
	}
	if _, err := os.Stat(dst); err == nil && !force {
		return fmt.Errorf("restore dst exists (pass force to overwrite): %s", dst)
	}
	if err := requireWritersStopped(dst); err != nil {
		return err
	}
	if err := removeSidecars(dst); err != nil {
		return err
	}
	if dir := filepath.Dir(dst); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".restore-tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return pingSQLite(dst)
}

func requireWritersStopped(dst string) error {
	if _, err := os.Stat(dst); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("restore dst: %w", err)
	}
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: dst})
	if err != nil {
		return fmt.Errorf("restore: stop writers first: %w", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.Exec("PRAGMA busy_timeout=0"); err != nil {
		return fmt.Errorf("restore: stop writers first: %w", err)
	}
	if _, err := sqlDB.Exec("BEGIN EXCLUSIVE"); err != nil {
		return fmt.Errorf("restore: destination is in use; stop writers first: %w", err)
	}
	if _, err := sqlDB.Exec("COMMIT"); err != nil {
		return err
	}
	return nil
}

func removeSidecars(dst string) error {
	for _, suf := range sidecarSuffixes {
		p := dst + suf
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("restore: remove sidecar %s: %w", p, err)
		}
	}
	return nil
}

func pingSQLite(path string) error {
	gdb, err := db.Open(db.Config{Driver: "sqlite", DSN: path})
	if err != nil {
		return err
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	return sqlDB.Ping()
}
