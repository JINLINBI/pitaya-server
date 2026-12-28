package cfgmgr

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
)

func writeGlobal(t *testing.T, dir string, raw string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "tbglobalconfig.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeItems(t *testing.T, dir string, raw string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "tbitem.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeShop(t *testing.T, dir string, raw string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "tbshop.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

const goodCfg = `[
  {
    "min_username_len": 3,
    "max_username_len": 32,
    "max_friends": 50,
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

const goodItems = `[
  {"id": 1001, "name": "gold", "max_stack": 999999},
  {"id": 2001, "name": "health_potion", "max_stack": 99}
]`

const goodShop = `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 5}
]`

func writeGoodTables(t *testing.T, dir string) {
	t.Helper()
	writeGlobal(t, dir, goodCfg)
	writeItems(t, dir, goodItems)
	writeShop(t, dir, goodShop)
	cfgtest.FillDir(t, dir)
}

// shopDisabled 允许缺 tbshop.json，对应 shop 模块关闭。
var shopDisabled = gencfg.AllowMissingModuleTables("shop")

func TestManagerReloadChangesBehavior(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)

	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatalf("max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
	}

	tight := `[
  {
    "min_username_len": 4,
    "max_username_len": 16,
    "max_friends": 2,
    "max_mailbox_title_len": 10,
    "max_mailbox_body_len": 20,
    "max_mailbox_messages": 3,
    "default_list_limit": 5,
    "max_lobby_members": 8,
    "max_chat_message_len": 12,
    "max_instance_members": 4,
    "max_rooms_per_process": 16
  }
]`
	writeGlobal(t, dir, tight)
	writeItems(t, dir, `[{"id": 2001, "name": "health_potion", "max_stack": 3}]`)
	if err := m.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	g := m.Get().TbGlobalConfig
	if g.MaxFriends != 2 || g.MaxLobbyMembers != 8 || g.MinUsernameLen != 4 {
		t.Fatalf("reload did not apply: %+v", g)
	}
	it := m.Get().TbItem.Get(2001)
	if it == nil || it.MaxStack != 3 {
		t.Fatalf("item reload: %+v", it)
	}
	sum := m.Summary()
	if sum["max_friends"] != 2 || sum["item_count"] != 1 {
		t.Fatalf("summary: %v", sum)
	}
}

func TestManagerReloadFailClosed(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}

	writeGlobal(t, dir, `[{"min_username_len": 10, "max_username_len": 5}]`)
	if err := m.Reload(context.Background()); err == nil {
		t.Fatal("expected validation error")
	}
	if m.Get().TbGlobalConfig.MaxFriends != 50 {
		t.Fatalf("bad reload mutated live cfg: %+v", m.Get().TbGlobalConfig)
	}

	writeGlobal(t, dir, `{not-json`)
	if err := m.Reload(context.Background()); err == nil {
		t.Fatal("expected parse error")
	}
	if m.Get().TbGlobalConfig.MaxUsernameLen != 32 {
		t.Fatalf("parse failure mutated live cfg")
	}
}

func TestManagerWatchReloads(t *testing.T) {
	dir := t.TempDir()
	writeGoodTables(t, dir)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.StartWatch(ctx); err != nil {
		t.Fatal(err)
	}
	defer m.StopWatch()

	tight := `[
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
	writeGlobal(t, dir, tight)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if m.Get().TbGlobalConfig.MaxFriends == 7 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("watch did not reload; max_friends=%d", m.Get().TbGlobalConfig.MaxFriends)
}
