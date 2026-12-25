package cfgmgr

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
)

// Snapshot 一次成功加载后的 JSON 表快照，供集群 peer 应用同一份数据。
type Snapshot struct {
	Origin string                     `json:"origin"`
	Hash   string                     `json:"hash"`
	Files  map[string]json.RawMessage `json:"files"`
}

func readSnapshotFiles(dataDir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("read cfg dir: %w", err)
	}
	files := make(map[string][]byte)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if filepath.Ext(name) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dataDir, name))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		files[name] = raw
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no json tables in %s", dataDir)
	}
	return files, nil
}

func canonicalJSON(raw []byte) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return raw
	}
	return buf.Bytes()
}

func hashFiles(files map[string][]byte) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(canonicalJSON(files[name]))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func snapshotFromFiles(origin string, files map[string][]byte) Snapshot {
	out := Snapshot{
		Origin: origin,
		Hash:   hashFiles(files),
		Files:  make(map[string]json.RawMessage, len(files)),
	}
	for name, raw := range files {
		cp := make([]byte, len(raw))
		copy(cp, raw)
		out.Files[name] = cp
	}
	return out
}

func filesFromSnapshot(snap Snapshot) (map[string][]byte, error) {
	if len(snap.Files) == 0 {
		return nil, fmt.Errorf("empty snapshot files")
	}
	files := make(map[string][]byte, len(snap.Files))
	for name, raw := range snap.Files {
		base := filepath.Base(name)
		if base != name || strings.Contains(name, "..") || filepath.Ext(name) != ".json" {
			return nil, fmt.Errorf("invalid snapshot file name %q", name)
		}
		if len(raw) == 0 {
			return nil, fmt.Errorf("empty snapshot file %s", name)
		}
		cp := make([]byte, len(raw))
		copy(cp, raw)
		files[name] = cp
	}
	got := hashFiles(files)
	if snap.Hash == "" || snap.Hash != got {
		return nil, fmt.Errorf("snapshot hash mismatch")
	}
	return files, nil
}

func loadTablesFromFiles(files map[string][]byte) (*gencfg.Tables, error) {
	return gencfg.NewTablesFromFiles(files)
}

func writeSnapshotFiles(dataDir string, files map[string][]byte) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	for name, raw := range files {
		path := filepath.Join(dataDir, name)
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, raw, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("rename %s: %w", name, err)
		}
	}
	return nil
}

// pruneSnapshotFiles 删除 dataDir 里不在已校验快照中的本地 *.json。
// 非 JSON 文件与子目录不动。调用方须先通过快照校验。
func pruneSnapshotFiles(dataDir string, keep map[string][]byte) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return fmt.Errorf("read cfg dir: %w", err)
	}
	var first error
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if filepath.Ext(name) != ".json" {
			continue
		}
		if _, ok := keep[name]; ok {
			continue
		}
		if err := os.Remove(filepath.Join(dataDir, name)); err != nil && !os.IsNotExist(err) {
			if first == nil {
				first = fmt.Errorf("remove leftover %s: %w", name, err)
			}
		}
	}
	return first
}
