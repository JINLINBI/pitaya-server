// Package migrate 用版本化 SQL 演进库表，替代进程启动时的 GORM AutoMigrate。
package migrate

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

//go:embed sql/*/*.sql
var sqlFS embed.FS

const versionTable = "schema_migrations"

// Applied 已记录的迁移版本。
type Applied struct {
	Version   int
	Name      string
	AppliedAt time.Time
}

type fileMig struct {
	Version int
	Name    string
	Up      string
	Down    string
}

// NormalizeDriver 把 DATABASE_DRIVER 归一成迁移目录名。
func NormalizeDriver(driver string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "sqlite", "":
		return "sqlite", nil
	case "postgres", "postgresql":
		return "postgres", nil
	case "mysql":
		return "mysql", nil
	default:
		return "", fmt.Errorf("unsupported migrate driver %q", driver)
	}
}

// Up 应用尚未执行的迁移（forward）。已是最新则 no-op。
func Up(gdb *gorm.DB, driver string) error {
	if gdb == nil {
		return fmt.Errorf("migrate: nil db")
	}
	dir, err := NormalizeDriver(driver)
	if err != nil {
		return err
	}
	if err := ensureVersionTable(gdb, dir); err != nil {
		return err
	}
	migs, err := load(dir)
	if err != nil {
		return err
	}
	applied, err := appliedSet(gdb)
	if err != nil {
		return err
	}
	for _, m := range migs {
		if applied[m.Version] {
			continue
		}
		if err := execSQL(gdb, m.Up); err != nil {
			return fmt.Errorf("migrate up %03d_%s: %w", m.Version, m.Name, err)
		}
		if err := record(gdb, m); err != nil {
			return fmt.Errorf("migrate record %03d_%s: %w", m.Version, m.Name, err)
		}
	}
	return nil
}

// Down 回滚最近 steps 个已应用版本；steps<=0 时回滚 1 步。
func Down(gdb *gorm.DB, driver string, steps int) error {
	if gdb == nil {
		return fmt.Errorf("migrate: nil db")
	}
	if steps <= 0 {
		steps = 1
	}
	dir, err := NormalizeDriver(driver)
	if err != nil {
		return err
	}
	if err := ensureVersionTable(gdb, dir); err != nil {
		return err
	}
	migs, err := load(dir)
	if err != nil {
		return err
	}
	byVer := make(map[int]fileMig, len(migs))
	for _, m := range migs {
		byVer[m.Version] = m
	}
	rows, err := Status(gdb)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	if steps > len(rows) {
		steps = len(rows)
	}
	for i := 0; i < steps; i++ {
		cur := rows[len(rows)-1-i]
		m, ok := byVer[cur.Version]
		if !ok {
			return fmt.Errorf("migrate down: missing files for version %d", cur.Version)
		}
		if strings.TrimSpace(m.Down) == "" {
			return fmt.Errorf("migrate down: %03d_%s has empty down SQL", m.Version, m.Name)
		}
		if err := execSQL(gdb, m.Down); err != nil {
			return fmt.Errorf("migrate down %03d_%s: %w", m.Version, m.Name, err)
		}
		if err := gdb.Exec("DELETE FROM "+versionTable+" WHERE version = ?", cur.Version).Error; err != nil {
			return fmt.Errorf("migrate unrecord %d: %w", cur.Version, err)
		}
	}
	return nil
}

// Status 返回已应用版本（升序）。
func Status(gdb *gorm.DB) ([]Applied, error) {
	if gdb == nil {
		return nil, fmt.Errorf("migrate: nil db")
	}
	if !gdb.Migrator().HasTable(versionTable) {
		return nil, nil
	}
	var rows []Applied
	if err := gdb.Raw("SELECT version, name, applied_at FROM " + versionTable + " ORDER BY version ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func ensureVersionTable(gdb *gorm.DB, dir string) error {
	var ddl string
	switch dir {
	case "sqlite":
		ddl = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  applied_at DATETIME NOT NULL
)`
	case "postgres":
		ddl = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version INTEGER PRIMARY KEY,
  name VARCHAR(128) NOT NULL,
  applied_at TIMESTAMPTZ NOT NULL
)`
	case "mysql":
		ddl = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version INT NOT NULL PRIMARY KEY,
  name VARCHAR(128) NOT NULL,
  applied_at DATETIME(3) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`
	}
	return gdb.Exec(ddl).Error
}

func appliedSet(gdb *gorm.DB) (map[int]bool, error) {
	rows, err := Status(gdb)
	if err != nil {
		return nil, err
	}
	out := make(map[int]bool, len(rows))
	for _, r := range rows {
		out[r.Version] = true
	}
	return out, nil
}

func record(gdb *gorm.DB, m fileMig) error {
	return gdb.Exec(
		"INSERT INTO "+versionTable+" (version, name, applied_at) VALUES (?, ?, ?)",
		m.Version, m.Name, time.Now().UTC(),
	).Error
}

func load(dir string) ([]fileMig, error) {
	entries, err := fs.ReadDir(sqlFS, "sql/"+dir)
	if err != nil {
		return nil, fmt.Errorf("migrate sql/%s: %w", dir, err)
	}
	byVer := map[int]*fileMig{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ver, migName, kind, ok := parseName(name)
		if !ok {
			return nil, fmt.Errorf("migrate: bad filename %s", name)
		}
		raw, err := sqlFS.ReadFile("sql/" + dir + "/" + name)
		if err != nil {
			return nil, err
		}
		m := byVer[ver]
		if m == nil {
			m = &fileMig{Version: ver, Name: migName}
			byVer[ver] = m
		}
		if m.Name != migName {
			return nil, fmt.Errorf("migrate: version %d name mismatch %s vs %s", ver, m.Name, migName)
		}
		switch kind {
		case "up":
			m.Up = string(raw)
		case "down":
			m.Down = string(raw)
		}
	}
	out := make([]fileMig, 0, len(byVer))
	for _, m := range byVer {
		if strings.TrimSpace(m.Up) == "" {
			return nil, fmt.Errorf("migrate: %03d_%s missing up SQL", m.Version, m.Name)
		}
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

func parseName(name string) (version int, migName, kind string, ok bool) {
	// 001_init.up.sql
	if !strings.HasSuffix(name, ".sql") {
		return 0, "", "", false
	}
	base := strings.TrimSuffix(name, ".sql")
	switch {
	case strings.HasSuffix(base, ".up"):
		kind = "up"
		base = strings.TrimSuffix(base, ".up")
	case strings.HasSuffix(base, ".down"):
		kind = "down"
		base = strings.TrimSuffix(base, ".down")
	default:
		return 0, "", "", false
	}
	under := strings.IndexByte(base, '_')
	if under <= 0 {
		return 0, "", "", false
	}
	ver, err := strconv.Atoi(base[:under])
	if err != nil || ver <= 0 {
		return 0, "", "", false
	}
	migName = base[under+1:]
	if migName == "" {
		return 0, "", "", false
	}
	return ver, migName, kind, true
}

func execSQL(gdb *gorm.DB, script string) error {
	for _, stmt := range splitSQL(script) {
		if err := gdb.Exec(stmt).Error; err != nil {
			return fmt.Errorf("%w\nstatement: %s", err, stmt)
		}
	}
	return nil
}

func splitSQL(script string) []string {
	var out []string
	var b strings.Builder
	lines := strings.Split(script, "\n")
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "--") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		if strings.HasSuffix(trim, ";") {
			stmt := strings.TrimSpace(b.String())
			stmt = strings.TrimSuffix(stmt, ";")
			stmt = strings.TrimSpace(stmt)
			if stmt != "" {
				out = append(out, stmt)
			}
			b.Reset()
		}
	}
	if rest := strings.TrimSpace(b.String()); rest != "" {
		out = append(out, rest)
	}
	return out
}
