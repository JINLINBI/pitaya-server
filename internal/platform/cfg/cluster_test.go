package cfgmgr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const tighterCfg = `[
  {
    "min_username_len": 3,
    "max_username_len": 32,
    "max_friends": 7,
    "max_mailbox_title_len": 64,
    "max_mailbox_body_len": 1024,
    "max_mailbox_messages": 100,
    "default_list_limit": 50,
    "max_lobby_members": 200,
    "max_chat_message_len": 256,
    "max_instance_members": 8,
    "max_rooms_per_process": 64
  }
]`

func attachBus(m *Manager, bus *MemoryBus, origin string) {
	m.SetOrigin(origin)
	m.SetNotifier(bus)
	bus.Subscribe(func(snap Snapshot) {
		_ = m.ApplyRemote(snap)
	})
}

func TestClusterNotifyAppliesSameSnapshot(t *testing.T) {
	originDir := t.TempDir()
	peerDir := t.TempDir()
	writeGoodTables(t, originDir)
	writeGoodTables(t, peerDir)

	origin, err := NewManager(originDir)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := NewManager(peerDir)
	if err != nil {
		t.Fatal(err)
	}
	bus := &MemoryBus{}
	attachBus(origin, bus, "account-5")
	attachBus(peer, bus, "room-10")

	writeGlobal(t, originDir, tighterCfg)
	writeItems(t, originDir, `[{"id": 2001, "name": "health_potion", "max_stack": 3}]`)
	if err := origin.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if peer.Get().TbGlobalConfig.MaxFriends != 7 {
		t.Fatalf("peer max_friends=%d", peer.Get().TbGlobalConfig.MaxFriends)
	}
	it := peer.Get().TbItem.Get(2001)
	if it == nil || it.MaxStack != 3 {
		t.Fatalf("peer item: %+v", it)
	}
	if origin.Hash() == "" || origin.Hash() != peer.Hash() {
		t.Fatalf("hash origin=%s peer=%s", origin.Hash(), peer.Hash())
	}
	raw, err := os.ReadFile(filepath.Join(peerDir, "tbglobalconfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != tighterCfg {
		t.Fatalf("peer disk not updated: %s", raw)
	}
}

func TestClusterNotifySkippedOnFailedReload(t *testing.T) {
	originDir := t.TempDir()
	peerDir := t.TempDir()
	writeGoodTables(t, originDir)
	writeGoodTables(t, peerDir)

	origin, err := NewManager(originDir)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := NewManager(peerDir)
	if err != nil {
		t.Fatal(err)
	}
	bus := &MemoryBus{}
	attachBus(origin, bus, "account-5")
	attachBus(peer, bus, "room-10")

	writeGlobal(t, originDir, `[{"min_username_len": 10, "max_username_len": 5}]`)
	if err := origin.Reload(context.Background()); err == nil {
		t.Fatal("expected fail-closed reload")
	}
	if origin.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatal("origin mutated")
	}
	if peer.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatal("peer should not change after origin fail")
	}
}

func TestApplyRemoteFailClosed(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	bad := Snapshot{
		Origin: "peer",
		Files: map[string]json.RawMessage{
			"tbglobalconfig.json": json.RawMessage(`[{"min_username_len": 10, "max_username_len": 5}]`),
			"tbitem.json":         json.RawMessage(goodItems),
		},
	}
	if err := m.ApplyRemote(bad); err == nil {
		t.Fatal("expected remote validation error")
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatalf("bad remote mutated live cfg: %+v", m.Get().TbGlobalConfig)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "tbglobalconfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != goodCfg {
		t.Fatalf("bad remote wrote disk: %s", raw)
	}
}

func TestApplyRemoteRejectsMissingHash(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := readSnapshotFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := snapshotFromFiles("peer", files)
	snap.Hash = ""
	if err := m.ApplyRemote(snap); err == nil {
		t.Fatal("expected missing hash error")
	}
}

func TestApplyRemoteRejectsHashMismatch(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := readSnapshotFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := snapshotFromFiles("peer", files)
	snap.Hash = "deadbeef"
	if err := m.ApplyRemote(snap); err == nil {
		t.Fatal("expected hash mismatch")
	}
}

func TestWatchReloadNotifiesPeer(t *testing.T) {
	originDir := t.TempDir()
	peerDir := t.TempDir()
	writeGoodTables(t, originDir)
	writeGoodTables(t, peerDir)

	origin, err := NewManager(originDir)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := NewManager(peerDir)
	if err != nil {
		t.Fatal(err)
	}
	bus := &MemoryBus{}
	attachBus(origin, bus, "connector-1")
	attachBus(peer, bus, "connector-2")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := origin.StartWatch(ctx); err != nil {
		t.Fatal(err)
	}
	defer origin.StopWatch()

	writeGlobal(t, originDir, tighterCfg)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if origin.Get().TbGlobalConfig.MaxFriends == 7 && peer.Get().TbGlobalConfig.MaxFriends == 7 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("watch notify failed origin=%d peer=%d",
		origin.Get().TbGlobalConfig.MaxFriends, peer.Get().TbGlobalConfig.MaxFriends)
}

func TestMonolithReloadWithoutNotifier(t *testing.T) {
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
