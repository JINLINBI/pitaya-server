package cfg

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
)

func TestGlobalConfigValidate(t *testing.T) {
	ok := &GlobalConfig{
		MinUsernameLen: 3, MaxUsernameLen: 32, MaxFriends: 10,
		MaxMailboxTitleLen: 8, MaxMailboxBodyLen: 16, MaxMailboxMessages: 5,
		DefaultListLimit: 20, MaxLobbyMembers: 50, MaxChatMessageLen: 100,
		MaxInstanceMembers: 8, MaxRoomsPerProcess: 64,
	}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := *ok
	bad.MinUsernameLen = 40
	if err := bad.Validate(); err == nil {
		t.Fatal("expected min>max error")
	}
	bad2 := *ok
	bad2.MaxFriends = 0
	if err := bad2.Validate(); err == nil {
		t.Fatal("expected max_friends error")
	}
	bad3 := *ok
	bad3.MaxInstanceMembers = 0
	if err := bad3.Validate(); err == nil {
		t.Fatal("expected max_instance_members error")
	}
	bad4 := *ok
	bad4.MaxRoomsPerProcess = 0
	if err := bad4.Validate(); err == nil {
		t.Fatal("expected max_rooms_per_process error")
	}
	bad5 := *ok
	bad5.StartingCurrency = -1
	if err := bad5.Validate(); err == nil {
		t.Fatal("expected starting_currency error")
	}
}

func TestItemConfigValidate(t *testing.T) {
	ok := &ItemConfig{ID: 1, Name: "x", MaxStack: 10}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := *ok
	bad.MaxStack = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("expected max_stack error")
	}
}

func TestNewTablesLoadsItemCatalog(t *testing.T) {
	dir := t.TempDir()
	write := func(name, raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tbglobalconfig.json", `[{
    "min_username_len": 3, "max_username_len": 32, "max_friends": 50,
    "max_mailbox_title_len": 64, "max_mailbox_body_len": 1024, "max_mailbox_messages": 100,
    "default_list_limit": 50, "max_lobby_members": 200, "max_chat_message_len": 256,
    "max_instance_members": 8, "max_rooms_per_process": 64
  }]`)
	write("tbitem.json", `[{"id": 9, "name": "gem", "max_stack": 20}]`)
	write("tbshop.json", `[{"sku":"gem","item_id":9,"price":5,"stock":10,"buy_limit":2}]`)
	cfgtest.FillDir(t, dir)
	tables, err := NewTables(dir)
	if err != nil {
		t.Fatal(err)
	}
	it := tables.TbItem.Get(9)
	if it == nil || it.Name != "gem" || it.MaxStack != 20 {
		t.Fatalf("item: %+v", it)
	}
	sk := tables.TbShop.Get("gem")
	if sk == nil || sk.Price != 5 || sk.Stock != 10 || sk.BuyLimit != 2 {
		t.Fatalf("shop: %+v", sk)
	}
	sum := tables.Summary()
	if sum["item_count"] != 1 || sum["shop_count"] != 1 {
		t.Fatalf("summary: %v", sum)
	}
}

func TestShopConfigValidate(t *testing.T) {
	ok := &ShopConfig{SKU: "potion", ItemID: 1, Price: 10, Stock: 5, BuyLimit: 2}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := *ok
	bad.SKU = "  "
	if err := bad.Validate(); err == nil {
		t.Fatal("expected sku error")
	}
	bad2 := *ok
	bad2.Price = 0
	if err := bad2.Validate(); err == nil {
		t.Fatal("expected price error")
	}
	bad3 := *ok
	bad3.Stock = 0
	if err := bad3.Validate(); err == nil {
		t.Fatal("expected stock error")
	}
	bad4 := *ok
	bad4.BuyLimit = 0
	if err := bad4.Validate(); err == nil {
		t.Fatal("expected buy_limit error")
	}
}
