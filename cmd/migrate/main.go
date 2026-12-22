package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"github.com/JINLINBI/pitaya-server/internal/platform/env"
	"github.com/JINLINBI/pitaya-server/internal/store/migrate"
)

func main() {
	driver := flag.String("driver", "", "sqlite | postgres | mysql（默认 DATABASE_DRIVER 或 sqlite）")
	dsn := flag.String("dsn", "", "DSN（默认 DATABASE_DSN 或 pitaya.db）")
	steps := flag.Int("steps", 1, "down 时回滚步数")
	flag.Parse()
	cmd := "status"
	if flag.NArg() > 0 {
		cmd = strings.ToLower(strings.TrimSpace(flag.Arg(0)))
	}

	settings := env.Load()
	cfg := db.ConfigFromEnv(settings)
	if strings.TrimSpace(*driver) != "" {
		cfg.Driver = strings.TrimSpace(*driver)
	}
	if strings.TrimSpace(*dsn) != "" {
		cfg.DSN = strings.TrimSpace(*dsn)
	}

	gdb, err := db.Open(cfg)
	if err != nil {
		log.Fatalf("open: %v", err)
	}

	switch cmd {
	case "up":
		if err := migrate.Up(gdb, cfg.Driver); err != nil {
			log.Fatalf("up: %v", err)
		}
		fmt.Println("migrate up: ok")
	case "down":
		if err := migrate.Down(gdb, cfg.Driver, *steps); err != nil {
			log.Fatalf("down: %v", err)
		}
		fmt.Println("migrate down: ok")
	case "status":
		rows, err := migrate.Status(gdb)
		if err != nil {
			log.Fatalf("status: %v", err)
		}
		if len(rows) == 0 {
			fmt.Println("no migrations applied")
			return
		}
		for _, r := range rows {
			fmt.Printf("%03d %s %s\n", r.Version, r.Name, r.AppliedAt.UTC().Format("2006-01-02T15:04:05Z"))
		}
	default:
		fmt.Fprintf(os.Stderr, "usage: migrate [--driver sqlite|postgres|mysql] [--dsn DSN] up|down|status\n")
		os.Exit(2)
	}
}
