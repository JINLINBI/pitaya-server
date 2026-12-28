package shop

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
	invdomain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/shop"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

const (
	player1ID = "1"
)

func handlerWithShop(t *testing.T) *Handler {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, player1ID)
	dir := t.TempDir()
	global := `[
  {
    "min_username_len": 3, "max_username_len": 32, "max_friends": 50,
    "max_mailbox_title_len": 64, "max_mailbox_body_len": 1024, "max_mailbox_messages": 100,
    "default_list_limit": 50, "max_lobby_members": 200, "max_chat_message_len": 256,
    "max_instance_members": 8, "max_rooms_per_process": 64,
    "starting_currency": 100
  }
]`
	if err := os.WriteFile(filepath.Join(dir, "tbglobalconfig.json"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tbitem.json"), []byte(`[{"id": 2001, "name": "health_potion", "max_stack": 99}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tbshop.json"), []byte(`[{"sku":"health_potion","item_id":2001,"price":10,"stock":100,"buy_limit":5}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgtest.FillDir(t, dir)
	tables, err := gencfg.NewTables(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(tables)
	cfg := func() *gencfg.Tables { return ptr.Load() }
	inv := invdomain.NewService(st.Inventory, cfg)
	return New(Deps{Shop: domain.NewService(st.Shop, cfg, inv)})
}

func TestShopHandlerRequiresBindAndBuy(t *testing.T) {
	h := handlerWithShop(t)

	unauth, err := h.List(handlertest.Unbound())
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound list: %+v err=%v", unauth, err)
	}
	unauthBuy, err := h.Buy(handlertest.Unbound(), &BuyReq{SKU: "health_potion"})
	if err != nil || unauthBuy.Code != 401 {
		t.Fatalf("unbound buy: %+v err=%v", unauthBuy, err)
	}

	ctx := handlertest.Bound(player1ID)
	list, err := h.List(ctx)
	if err != nil || list.Code != 200 || list.Balance != 100 || len(list.Offers) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}

	bought, err := h.Buy(ctx, &BuyReq{SKU: "health_potion"})
	if err != nil || bought.Code != 200 || bought.Paid != 10 || bought.Balance != 90 ||
		bought.ItemID != 2001 || bought.Quantity != 1 || bought.StackQty != 1 {
		t.Fatalf("buy: %+v err=%v", bought, err)
	}

	again, err := h.List(ctx)
	if err != nil || again.Code != 200 || again.Balance != 90 || again.Offers[0].Sold != 1 {
		t.Fatalf("list after buy: %+v err=%v", again, err)
	}
}

func TestShopHandlerRejectsDisabledAccount(t *testing.T) {
	h := handlerWithShop(t)
	handlertest.UseDisabledAccounts(t, player1ID)
	ctx := handlertest.Bound(player1ID)
	handlertest.DisabledCheck(t, "list")(h.List(ctx))
	handlertest.DisabledCheck(t, "buy")(h.Buy(ctx, &BuyReq{SKU: "health_potion"}))
}
