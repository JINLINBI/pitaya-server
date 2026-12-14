package db

import (
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/env"
)

func TestConfigFromEnv(t *testing.T) {
	cfg := ConfigFromEnv(env.Settings{
		DatabaseDriver: "postgres",
		DatabaseDSN:    "postgres://u:p@localhost/db",
	})
	if cfg.Driver != "postgres" || cfg.DSN != "postgres://u:p@localhost/db" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestDialectorFor(t *testing.T) {
	cases := []struct {
		driver string
		ok     bool
	}{
		{"sqlite", true},
		{"SQLite", true},
		{"postgres", true},
		{"postgresql", true},
		{"mysql", true},
		{"", false},
		{"oracle", false},
	}
	for _, c := range cases {
		d, err := dialectorFor(Config{Driver: c.driver, DSN: "unused"})
		if c.ok {
			if err != nil || d == nil {
				t.Fatalf("driver %q: want dialector, got err=%v", c.driver, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("driver %q: want error", c.driver)
		}
		if !strings.Contains(err.Error(), "unsupported DATABASE_DRIVER") {
			t.Fatalf("driver %q: unexpected err %v", c.driver, err)
		}
	}
}

func TestOpenUnsupportedDriver(t *testing.T) {
	_, err := Open(Config{Driver: "oracle", DSN: "x"})
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("want unsupported error, got %v", err)
	}
}

func TestOpenMemoryAndMigrate(t *testing.T) {
	type row struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	gdb, err := OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	if err := Migrate(gdb, &row{}); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := gdb.Create(&row{Name: "a"}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	var n int64
	if err := gdb.Model(&row{}).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("count: n=%d err=%v", n, err)
	}
}

func TestOpenMemoryIsolated(t *testing.T) {
	type row struct {
		ID uint `gorm:"primaryKey"`
	}
	a, err := OpenMemory()
	if err != nil {
		t.Fatalf("a: %v", err)
	}
	b, err := OpenMemory()
	if err != nil {
		t.Fatalf("b: %v", err)
	}
	if err := Migrate(a, &row{}); err != nil {
		t.Fatalf("migrate a: %v", err)
	}
	if err := Migrate(b, &row{}); err != nil {
		t.Fatalf("migrate b: %v", err)
	}
	if err := a.Create(&row{}).Error; err != nil {
		t.Fatalf("create a: %v", err)
	}
	var na, nb int64
	_ = a.Model(&row{}).Count(&na)
	_ = b.Model(&row{}).Count(&nb)
	if na != 1 || nb != 0 {
		t.Fatalf("want isolated memory DBs, got a=%d b=%d", na, nb)
	}
}

func TestMigrateNilAndEmpty(t *testing.T) {
	if err := Migrate(nil); err == nil {
		t.Fatal("nil db should error")
	}
	gdb, err := OpenMemory()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := Migrate(gdb); err != nil {
		t.Fatalf("empty models should be no-op: %v", err)
	}
}

func TestOpenSQLiteFile(t *testing.T) {
	dir := t.TempDir()
	gdb, err := Open(Config{Driver: "sqlite", DSN: dir + "/t.db"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("DB(): %v", err)
	}
	if err := sqlDB.Ping(); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}
