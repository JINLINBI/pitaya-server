package cfgmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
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

func (s *blockingGetStore) GetWithRevision(ctx context.Context) (Snapshot, bool, int64, error) {
	snap, found, rev, err := s.MemoryStore.GetWithRevision(ctx)
	first := false
	s.once.Do(func() {
		first = true
		close(s.started)
	})
	if first {
		select {
		case <-s.release:
		case <-ctx.Done():
			return Snapshot{}, false, 0, ctx.Err()
		}
	}
	return snap, found, rev, err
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

func TestSeedIfEmptyPublishesLocalSnapshot(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	m.SetOrigin("account-5")
	m.SetStore(store)
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.Puts() != 0 {
		t.Fatalf("catch-up wrote empty store: puts=%d", store.Puts())
	}
	if err := m.SeedIfEmpty(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, found, err := store.Get(context.Background())
	if err != nil || !found {
		t.Fatalf("seed get: found=%v err=%v", found, err)
	}
	if snap.Hash != m.Hash() {
		t.Fatalf("seed hash=%s manager=%s", snap.Hash, m.Hash())
	}
	if snap.Origin != "account-5" {
		t.Fatalf("origin=%s", snap.Origin)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatalf("seed mutated live cfg: %d", m.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestSeedIfEmptyDoesNotOverwriteNewerSnapshot(t *testing.T) {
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
	late.SetStore(store)
	putsBefore := store.Puts()
	if err := late.SeedIfEmpty(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.Puts() != putsBefore {
		t.Fatalf("seed overwrote existing snapshot: puts %d -> %d", putsBefore, store.Puts())
	}
	if late.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("late should apply stored snapshot, max_friends=%d", late.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestSeedIfEmptyLostRaceAppliesWinner(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}

	winnerDir := t.TempDir()
	writeGoodTables(t, winnerDir)
	writeGlobal(t, winnerDir, tighterCfg)
	files, err := readSnapshotFiles(winnerDir)
	if err != nil {
		t.Fatal(err)
	}
	winner := snapshotFromFiles("winner", files)

	store := &raceSeedStore{winner: winner}
	m.SetStore(store)
	if err := m.SeedIfEmpty(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("lost race should apply winner, max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestCatchUpSkipsStaleRevision(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	m.SetStore(store)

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

	if err := store.Put(context.Background(), newSnap); err != nil {
		t.Fatal(err)
	}
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("want newer snapshot applied, max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
	}

	stale := &staleRevisionStore{MemoryStore: store, snap: oldSnap, rev: 1}
	m.storeRev.Store(2)
	m.SetStore(stale)
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("stale revision applied: max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
	}
}

func TestRuntimeWatchCatchUpAppliesNewerSnapshot(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &MemoryStore{}
	m.SetOrigin("room-10")
	m.SetStore(store)
	if err := m.SeedIfEmpty(context.Background()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchCh, err := store.Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-watchCh:
			_ = m.CatchUp(context.Background())
		}
	}()

	peerDir := t.TempDir()
	writeGoodTables(t, peerDir)
	writeGlobal(t, peerDir, tighterCfg)
	files, err := readSnapshotFiles(peerDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(context.Background(), snapshotFromFiles("peer", files)); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.Get().TbGlobalConfig.MaxFriends == 7 {
			cancel()
			<-done
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("watch catch-up did not apply newer snapshot, max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
}

func TestRuntimeCatchUpContinuesAfterWatchClosed(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &dropWatchStore{MemoryStore: &MemoryStore{}, first: make(chan struct{})}
	m.SetOrigin("room-10")
	m.SetStore(store)
	if err := m.SeedIfEmpty(context.Background()); err != nil {
		t.Fatal(err)
	}
	getsAfterSeed := store.Gets()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchCh, err := store.Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runRuntimeCatchUp(ctx, m, store, watchCh, 30*time.Millisecond)
	}()

	close(store.first)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.Gets() > getsAfterSeed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if store.Gets() <= getsAfterSeed {
		t.Fatal("watch close did not trigger catch-up")
	}

	peerDir := t.TempDir()
	writeGoodTables(t, peerDir)
	writeGlobal(t, peerDir, tighterCfg)
	files, err := readSnapshotFiles(peerDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(context.Background(), snapshotFromFiles("peer", files)); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.Get().TbGlobalConfig.MaxFriends == 7 {
			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("catch-up loop did not stop after cancel")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("closed watch stopped later catch-up, max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
}

// raceSeedStore 模拟首启 PutIfAbsent 输掉：Get 先看到空，写入时已被别人占住。
type raceSeedStore struct {
	MemoryStore
	winner Snapshot
	gets   int
}

func (s *raceSeedStore) Get(ctx context.Context) (Snapshot, bool, error) {
	s.gets++
	if s.gets == 1 {
		return Snapshot{}, false, nil
	}
	return s.MemoryStore.Get(ctx)
}

func (s *raceSeedStore) GetWithRevision(ctx context.Context) (Snapshot, bool, int64, error) {
	snap, found, err := s.Get(ctx)
	if err != nil {
		return snap, found, 0, err
	}
	if !found {
		return Snapshot{}, false, 0, nil
	}
	_, _, rev, revErr := s.MemoryStore.GetWithRevision(ctx)
	return snap, found, rev, revErr
}

func (s *raceSeedStore) PutIfAbsent(ctx context.Context, snap Snapshot) (bool, error) {
	if err := s.MemoryStore.Put(ctx, s.winner); err != nil {
		return false, err
	}
	_ = snap
	return false, nil
}

type staleRevisionStore struct {
	*MemoryStore
	snap Snapshot
	rev  int64
}

func (s *staleRevisionStore) Get(context.Context) (Snapshot, bool, error) {
	return s.snap, true, nil
}

func (s *staleRevisionStore) GetWithRevision(context.Context) (Snapshot, bool, int64, error) {
	return s.snap, true, s.rev, nil
}

// dropWatchStore 第一次 Watch 可由测试关闭；之后 Watch 失败，用来证明周期 CatchUp 仍继续。
type dropWatchStore struct {
	*MemoryStore
	first   chan struct{}
	watches atomic.Int32
	gets    atomic.Int64
}

func (s *dropWatchStore) Watch(context.Context) (<-chan struct{}, error) {
	if s.watches.Add(1) == 1 {
		return s.first, nil
	}
	return nil, errors.New("watch unavailable")
}

func (s *dropWatchStore) Gets() int64 {
	return s.gets.Load()
}

func (s *dropWatchStore) Get(ctx context.Context) (Snapshot, bool, error) {
	s.gets.Add(1)
	return s.MemoryStore.Get(ctx)
}

func (s *dropWatchStore) GetWithRevision(ctx context.Context) (Snapshot, bool, int64, error) {
	s.gets.Add(1)
	return s.MemoryStore.GetWithRevision(ctx)
}

func TestCatchUpAppliesLegacySnapshotWithoutShop(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir, shopDisabled)
	if err != nil {
		t.Fatal(err)
	}
	if m.Get().TbShop == nil || m.Get().TbShop.Len() == 0 {
		t.Fatal("image disk should load shop catalog")
	}
	legacy := cfgtest.FillFiles(t, map[string][]byte{
		"tbglobalconfig.json": []byte(goodCfg),
		"tbitem.json":         []byte(goodItems),
	})
	store := &MemoryStore{}
	if err := store.Put(context.Background(), snapshotFromFiles("peer", legacy)); err != nil {
		t.Fatal(err)
	}
	m.SetStore(store)
	if err := m.CatchUp(context.Background()); err != nil {
		t.Fatalf("snapshot without shop must catch up when shop is disabled: %v", err)
	}
	if m.Get().TbShop == nil || m.Get().TbShop.Len() != 0 {
		t.Fatalf("want empty shop catalog after legacy catch-up")
	}
	if _, err := os.Stat(filepath.Join(dir, "tbshop.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy catch-up should drop local tbshop.json: %v", err)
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
