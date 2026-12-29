package cfgmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
	"github.com/JINLINBI/pitaya-server/internal/health"
)

// blockSnapshotWrite 用同名目录占住 *.json.tmp，使 writeSnapshotFiles 失败（root 下同样生效）。
func blockSnapshotWrite(t *testing.T, dir string) (unblock func()) {
	t.Helper()
	names := []string{"tbglobalconfig.json", "tbitem.json", "tbshop.json"}
	for _, name := range names {
		if err := os.Mkdir(filepath.Join(dir, name+".tmp"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		for _, name := range names {
			if err := os.Remove(filepath.Join(dir, name+".tmp")); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func diskHash(t *testing.T, dir string) string {
	t.Helper()
	files, err := readSnapshotFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	return hashFiles(files)
}

func remoteSnapshot(t *testing.T, global string) Snapshot {
	return snapshotFromFiles("peer", cfgtest.FillFiles(t, map[string][]byte{
		"tbglobalconfig.json": []byte(global),
		"tbitem.json":         []byte(goodItems),
		"tbshop.json":         []byte(goodShop),
	}))
}

func captureCfgLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

// newStaleDiskManager 返回已在内存应用远端快照、但磁盘仍是旧内容的 Manager。
func newStaleDiskManager(t *testing.T) (m *Manager, dir string, store *MemoryStore, snap Snapshot, unblock func()) {
	t.Helper()
	dir = t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store = &MemoryStore{}
	snap = remoteSnapshot(t, tighterCfg)
	if err := store.Put(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	m.SetStore(store)
	unblock = blockSnapshotWrite(t, dir)
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatalf("disk write failure should not reject remote snapshot: %v", err)
	}
	if m.Hash() != snap.Hash || m.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("remote snapshot not applied in memory: hash=%s", m.Hash())
	}
	if diskHash(t, dir) == snap.Hash {
		t.Fatal("expected stale disk after failed write")
	}
	return m, dir, store, snap, unblock
}

func assertStoreUnchanged(t *testing.T, store *MemoryStore, puts int, hash string) {
	t.Helper()
	if store.Puts() != puts {
		t.Fatalf("store puts=%d want %d", store.Puts(), puts)
	}
	got, found, err := store.Get(context.Background())
	if err != nil || !found {
		t.Fatalf("store get found=%v err=%v", found, err)
	}
	if got.Hash != hash {
		t.Fatalf("store hash=%s want %s", got.Hash, hash)
	}
}

func TestApplyRemoteDiskPendingObservability(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := remoteSnapshot(t, tighterCfg)
	unblock := blockSnapshotWrite(t, dir)

	if err := m.ApplyRemote(snap); err != nil {
		t.Fatal(err)
	}
	if m.Hash() != snap.Hash {
		t.Fatalf("memory hash=%s want %s", m.Hash(), snap.Hash)
	}
	if !m.DiskPending() {
		t.Fatal("DiskPending() should be true after failed applyRemote disk sync")
	}
	wantPending := len(snap.Files)
	ops := m.OpsState()
	if !ops.DiskPending || ops.PendingFiles != wantPending {
		t.Fatalf("OpsState()=%+v want PendingFiles=%d", ops, wantPending)
	}
	if diskHash(t, dir) == snap.Hash {
		t.Fatal("disk should stay stale while writes are blocked")
	}

	unblock()
	if err := m.ApplyRemote(snap); err != nil {
		t.Fatal(err)
	}
	if m.DiskPending() {
		t.Fatal("DiskPending() should clear after disk recovery")
	}
	ops = m.OpsState()
	if ops.DiskPending || ops.PendingFiles != 0 {
		t.Fatalf("OpsState() after recovery=%+v", ops)
	}
	if got := diskHash(t, dir); got != snap.Hash {
		t.Fatalf("disk hash=%s want %s", got, snap.Hash)
	}
}

func TestReloadRefusesStaleDiskAfterFailedSnapshotWrite(t *testing.T) {
	m, _, store, snap, _ := newStaleDiskManager(t)
	published := 0
	bus := &MemoryBus{}
	bus.Subscribe(func(Snapshot) { published++ })
	m.SetNotifier(bus)
	puts := store.Puts()

	if err := m.Reload(context.Background()); err == nil {
		t.Fatal("expected reload to refuse stale disk")
	}
	if err := m.reloadFromWatch(context.Background()); err == nil {
		t.Fatal("expected watch reload to refuse stale disk")
	}
	assertStoreUnchanged(t, store, puts, snap.Hash)
	if published != 0 {
		t.Fatalf("stale disk was broadcast %d times", published)
	}
	if m.Hash() != snap.Hash {
		t.Fatalf("memory hash changed to %s", m.Hash())
	}
}

func TestCatchUpSameHashRetriesFailedSnapshotWrite(t *testing.T) {
	logs := captureCfgLog(t)
	m, dir, store, snap, unblock := newStaleDiskManager(t)
	puts := store.Puts()
	writeLeftover(t, dir, "leftover.json", `[]`)

	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if diskHash(t, dir) == snap.Hash {
		t.Fatal("disk should stay stale while writes are blocked")
	}
	assertFileExists(t, dir, "leftover.json")
	if err := m.Reload(context.Background()); err == nil {
		t.Fatal("expected reload to stay refused while retry fails")
	}

	unblock()
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := diskHash(t, dir); got != snap.Hash {
		t.Fatalf("disk hash=%s want %s", got, snap.Hash)
	}
	assertFileGone(t, dir, "leftover.json")
	assertStoreUnchanged(t, store, puts, snap.Hash)

	out := logs.String()
	if !strings.Contains(out, "cfg remote disk write failed") {
		t.Fatalf("missing failure log: %s", out)
	}
	if !strings.Contains(out, "cfg remote disk sync recovered") {
		t.Fatalf("missing recovery log: %s", out)
	}

	// 恢复后同 hash 的 catch-up 不再重写，保留运维尚未 reload 的本地修改。
	writeGlobal(t, dir, goodCfg)
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	edited := diskHash(t, dir)
	if edited == snap.Hash {
		t.Fatal("same-hash catch-up overwrote a local edit after recovery")
	}
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertStoreUnchanged(t, store, puts+1, edited)
}

func TestReloadRepairsPendingSnapshotWrite(t *testing.T) {
	m, dir, store, snap, unblock := newStaleDiskManager(t)
	puts := store.Puts()
	unblock()

	if err := m.reloadFromWatch(context.Background()); err == nil {
		t.Fatal("expected watch reload to wait for disk recovery")
	}
	assertStoreUnchanged(t, store, puts, snap.Hash)

	published := 0
	bus := &MemoryBus{}
	bus.Subscribe(func(Snapshot) { published++ })
	m.SetNotifier(bus)
	edit := strings.Replace(tighterCfg, `"max_friends": 7`, `"max_friends": 11`, 1)
	writeGlobal(t, dir, edit)

	err := m.Reload(context.Background())
	if err == nil || !strings.Contains(err.Error(), "repaired") || !strings.Contains(err.Error(), "reapply") {
		t.Fatalf("expected disk repaired error, got %v", err)
	}
	if got := diskHash(t, dir); got != snap.Hash {
		t.Fatalf("disk hash=%s want %s", got, snap.Hash)
	}
	assertStoreUnchanged(t, store, puts, snap.Hash)
	if published != 0 {
		t.Fatalf("repairing reload broadcast %d times", published)
	}
	if m.Hash() != snap.Hash {
		t.Fatalf("memory hash changed to %s", m.Hash())
	}

	writeGlobal(t, dir, edit)
	edited := diskHash(t, dir)
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertStoreUnchanged(t, store, puts+1, edited)
	if published != 1 || m.Get().TbGlobalConfig.MaxFriends != 11 {
		t.Fatalf("following reload published=%d max_friends=%d", published, m.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestReloadContinuesWhenPendingDiskAlreadyMatches(t *testing.T) {
	m, dir, store, snap, _ := newStaleDiskManager(t)
	puts := store.Puts()
	writeGlobal(t, dir, tighterCfg)

	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertStoreUnchanged(t, store, puts+1, snap.Hash)
}

func TestAdminReloadSurfacesDiskRepair(t *testing.T) {
	m, _, store, snap, unblock := newStaleDiskManager(t)
	puts := store.Puts()
	unblock()

	hs := health.New()
	hs.SetReady(true)
	hs.SetAdmin(health.AdminHooks{
		AdminToken: "token",
		OnCfgReload: func() (string, map[string]int32, error) {
			if err := m.Reload(context.Background()); err != nil {
				return "", nil, err
			}
			return m.Hash(), m.Summary(), nil
		},
	})
	handler := hs.Handler()
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/admin/cfg/reload", nil)
		req.Header.Set("X-Admin-Token", "token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	rec := post()
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body["error"], "repaired") || !strings.Contains(body["error"], "reapply your change") {
		t.Fatalf("unexpected error body: %s", rec.Body.String())
	}
	assertStoreUnchanged(t, store, puts, snap.Hash)

	if rec := post(); rec.Code != http.StatusOK {
		t.Fatalf("following reload status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestNewerSnapshotReplacesPendingDiskWrite(t *testing.T) {
	m, dir, store, _, unblock := newStaleDiskManager(t)
	newer := remoteSnapshot(t, strings.Replace(tighterCfg, `"max_friends": 7`, `"max_friends": 9`, 1))
	if err := store.Put(context.Background(), newer); err != nil {
		t.Fatal(err)
	}
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Hash() != newer.Hash {
		t.Fatalf("memory hash=%s want %s", m.Hash(), newer.Hash)
	}
	unblock()
	if err := m.Reload(context.Background()); err == nil {
		t.Fatal("expected disk repaired error")
	}
	if got := diskHash(t, dir); got != newer.Hash {
		t.Fatalf("disk hash=%s want %s", got, newer.Hash)
	}
	assertStoreUnchanged(t, store, 2, newer.Hash)
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertStoreUnchanged(t, store, 3, newer.Hash)
}

func TestSeedIfEmptyRefusesStaleDisk(t *testing.T) {
	m, dir, _, snap, unblock := newStaleDiskManager(t)
	empty := &MemoryStore{}
	m.SetStore(empty)

	if err := m.SeedIfEmpty(context.Background()); err == nil {
		t.Fatal("expected seed to refuse stale disk")
	}
	if empty.Puts() != 0 {
		t.Fatalf("seeded stale disk, puts=%d", empty.Puts())
	}

	unblock()
	if err := m.SeedIfEmpty(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := diskHash(t, dir); got != snap.Hash {
		t.Fatalf("disk hash=%s want %s", got, snap.Hash)
	}
	assertStoreUnchanged(t, empty, 1, snap.Hash)
}
