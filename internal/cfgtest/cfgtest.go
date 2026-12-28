// Package cfgtest 为只构造内置表的配置夹具补上脚手架生成的 Luban 表。
package cfgtest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

var builtin = map[string]bool{
	"tbglobalconfig.json": true,
	"tbitem.json":         true,
	"tbshop.json":         true,
}

// ScaffoldTables 返回仓库 data/cfg 中内置表以外的 JSON 表。
func ScaffoldTables(t testing.TB) map[string][]byte {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "data", "cfg")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".json" || builtin[name] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[name] = raw
	}
	return out
}

// FillDir 把脚手架表写入夹具目录，已存在的文件不覆盖。
func FillDir(t testing.TB, dir string) {
	t.Helper()
	for name, raw := range ScaffoldTables(t) {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// FillFiles 把脚手架表补进内存夹具，已存在的表不覆盖。
func FillFiles(t testing.TB, files map[string][]byte) map[string][]byte {
	t.Helper()
	for name, raw := range ScaffoldTables(t) {
		if _, ok := files[name]; !ok {
			files[name] = raw
		}
	}
	return files
}
