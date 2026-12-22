package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/platform/sqlitebak"
)

func main() {
	src := flag.String("src", "", "源 SQLite 文件")
	dst := flag.String("dst", "", "目标文件")
	force := flag.Bool("force", false, "restore 时覆盖已存在的目标")
	flag.Parse()
	cmd := ""
	if flag.NArg() > 0 {
		cmd = strings.ToLower(strings.TrimSpace(flag.Arg(0)))
	}
	switch cmd {
	case "backup":
		if err := sqlitebak.Backup(*src, *dst); err != nil {
			log.Fatalf("backup: %v", err)
		}
		fmt.Printf("backup ok: %s -> %s\n", *src, *dst)
	case "restore":
		if err := sqlitebak.Restore(*src, *dst, *force); err != nil {
			log.Fatalf("restore: %v", err)
		}
		fmt.Printf("restore ok: %s -> %s\n", *src, *dst)
	default:
		fmt.Fprintln(os.Stderr, "usage: sqlitebak backup|restore --src PATH --dst PATH [--force]")
		fmt.Fprintln(os.Stderr, "restore: stop writers first; sidecars -wal/-shm/-journal next to dst are removed")
		os.Exit(2)
	}
}
