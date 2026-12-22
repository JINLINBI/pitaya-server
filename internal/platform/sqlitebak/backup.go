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

// Restore 把备份文件复制回目标路径。调用方须先停写该库的进程。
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
