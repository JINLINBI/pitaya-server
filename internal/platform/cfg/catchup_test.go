package cfgmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type blockingGetStore struct {
	MemoryStore
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockingGetStore) Get(ctx context.Context) (Snapshot, bool, error) {
	snap, found, err := s.MemoryStore.Get(ctx)
	first := false
	s.once.Do(func() {
		first = true
		close(s.started)
	})
	if first {
		select {
		case <-s.release:
		case <-ctx.Done():
			return Snapshot{}, false, ctx.Err()
		}
	}
	return snap, found, err
}

type failStore struct{}

func (failStore) Put(context.Context, Snapshot) error {
	return errors.New("etcd down")
}

func (failStore) Get(context.Context) (Snapshot, bool, error) {
	return Snapshot{}, false, errors.New("etcd down")
}

func TestReloadPersistsSnapshot(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	m.SetOrigin("account-5")
	m.SetStore(store)

	writeGlobal(t, dir, tighterCfg)
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.Puts() != 1 {
		t.Fatalf("puts=%d", store.Puts())
	}
	snap, found, err := store.Get(context.Background())
	if err != nil || !found {
		t.Fatalf("get: found=%v err=%v", found, err)
	}
	if snap.Hash != m.Hash() {
		t.Fatalf("store hash=%s manager=%s", snap.Hash, m.Hash())
	}
}

func TestReloadPersistFailClosed(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.SetStore(failStore{})
	writeGlobal(t, dir, tighterCfg)
	if err := m.Reload(context.Background()); err == nil {
		t.Fatal("expected persist error")
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatalf("persist failure mutated live cfg: %+v", m.Get().TbGlobalConfig)
	}
}

func TestCatchUpAppliesStoredSnapshot(t *testing.T) {
	originDir := t.TempDir()
	lateDir := t.TempDir()
	writeGoodTables(t, originDir)
	writeGoodTables(t, lateDir)

	origin, err := NewManager(originDir)
	if err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	origin.SetOrigin("room-10")
	origin.SetStore(store)

	writeGlobal(t, originDir, tighterCfg)
	if err := origin.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}

	late, err := NewManager(lateDir)
	if err != nil {
		t.Fatal(err)
	}
	if late.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatal("late node should start from local disk")
	}
	late.SetStore(store)
	putsBefore := store.Puts()
	if err := late.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if late.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("catch-up max_friends=%d", late.Get().TbGlobalConfig.MaxFriends)
	}
	if late.Hash() != origin.Hash() {
		t.Fatalf("hash late=%s origin=%s", late.Hash(), origin.Hash())
	}
	if store.Puts() != putsBefore {
		t.Fatalf("catch-up rewrote store: puts %d -> %d", putsBefore, store.Puts())
	}
	raw, err := os.ReadFile(filepath.Join(lateDir, "tbglobalconfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"max_friends":7`)) && !bytes.Contains(raw, []byte(`"max_friends": 7`)) {
		t.Fatalf("late disk not updated: %s", raw)
	}
}

func TestCatchUpDoesNotClobberNewerRemoteApply(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}

	oldDir := t.TempDir()
	writeGoodTables(t, oldDir)
	oldFiles, err := readSnapshotFiles(oldDir)
	if err != nil {
		t.Fatal(err)
	}
	oldSnap := snapshotFromFiles("old", oldFiles)

	newDir := t.TempDir()
	writeGoodTables(t, newDir)
	writeGlobal(t, newDir, tighterCfg)
	newFiles, err := readSnapshotFiles(newDir)
	if err != nil {
		t.Fatal(err)
	}
	newSnap := snapshotFromFiles("new", newFiles)

	store := &blockingGetStore{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	if err := store.Put(context.Background(), oldSnap); err != nil {
		t.Fatal(err)
	}
	m.SetStore(store)

	errCh := make(chan error, 1)
	go func() { errCh <- m.CatchUp(context.Background()) }()
	select {
	case <-store.started:
	case <-time.After(2 * time.Second):
		t.Fatal("catch-up Get did not start")
	}

	applied := make(chan error, 1)
	go func() {
		// 生产路径是先写 etcd 再广播；这里同步更新 store，避免重试拉到过期快照。
		if err := store.Put(context.Background(), newSnap); err != nil {
			applied <- err
			return
		}
		applied <- m.ApplyRemote(newSnap)
	}()
	time.Sleep(50 * time.Millisecond)
	close(store.release)

	if err := <-errCh; err != nil {
		t.Fatalf("catch-up: %v", err)
	}
	if err := <-applied; err != nil {
		t.Fatalf("apply remote: %v", err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("newer snapshot lost: max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestCatchUpEmptyStoreKeepsLocal(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.SetStore(&MemoryStore{})
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatalf("empty store mutated cfg: %d", m.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestCatchUpFailClosedOnBadSnapshot(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	bad := Snapshot{
		Origin: "peer",
		Hash:   "deadbeef",
		Files: map[string]json.RawMessage{
			"tbglobalconfig.json": json.RawMessage(tighterCfg),
			"tbitem.json":         json.RawMessage(goodItems),
		},
	}
	if err := store.Put(context.Background(), bad); err != nil {
		t.Fatal(err)
	}
	m.SetStore(store)
	if err := m.CatchUp(context.Background()); err == nil {
		t.Fatal("expected catch-up validation error")
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatalf("bad catch-up mutated live cfg")
	}
}

func TestCatchUpStoreErrorFailClosed(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.SetStore(failStore{})
	if err := m.CatchUp(context.Background()); err == nil {
		t.Fatal("expected store error")
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatal("store error mutated cfg")
	}
}

func TestSnapshotJSONRoundTripApplies(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeGlobal(t, dir, tighterCfg)
	files, err := readSnapshotFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := snapshotFromFiles("peer", files)
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Snapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyRemote(decoded); err != nil {
		t.Fatalf("json roundtrip apply: %v", err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestApplyRemoteDoesNotPersist(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	m.SetStore(store)

	files, err := readSnapshotFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeGlobal(t, dir, tighterCfg)
	newFiles, err := readSnapshotFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = files
	snap := snapshotFromFiles("peer", newFiles)
	if err := m.ApplyRemote(snap); err != nil {
		t.Fatal(err)
	}
	if store.Puts() != 0 {
		t.Fatalf("apply remote persisted: puts=%d", store.Puts())
	}
}

func TestMonolithReloadWithoutStore(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeGlobal(t, dir, tighterCfg)
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("monolith reload: %d", m.Get().TbGlobalConfig.MaxFriends)
	}
}
