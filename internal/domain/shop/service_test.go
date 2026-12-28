package shop

import (
	"context"
	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func writeCfgDir(t *testing.T, globalExtra, itemJSON, shopJSON string) string {
	t.Helper()
	dir := t.TempDir()
	global := `[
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
    "max_rooms_per_process": 64` + globalExtra + `
  }
]`
	if err := os.WriteFile(filepath.Join(dir, "tbglobalconfig.json"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tbitem.json"), []byte(itemJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tbshop.json"), []byte(shopJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func loadTables(t *testing.T, dataDir string) *gencfg.Tables {
	t.Helper()
	cfgtest.FillDir(t, dataDir)
	tables, err := gencfg.NewTables(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	return tables
}

func openSvc(t *testing.T, cfg func() *gencfg.Tables) (*Service, *inventory.Service) {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Wallet{}, &StockSold{}, &Purchase{}, &inventory.Stack{}); err != nil {
		t.Fatal(err)
	}
	inv := inventory.NewService(inventory.NewRepository(gdb), cfg)
	return NewService(NewRepository(gdb), cfg, inv), inv
}

func defaultItems() string {
	return `[
  {"id": 2001, "name": "health_potion", "max_stack": 99},
  {"id": 2002, "name": "mana_potion", "max_stack": 50}
]`
}

func TestListCatalogAndStartingBalance(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 100`, defaultItems(), `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 5},
  {"sku": "mana_potion", "item_id": 2002, "price": 15, "stock": 50, "buy_limit": 3}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, _ := openSvc(t, ptr.Load)
	ctx := context.Background()

	cat, err := svc.List(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if cat.Balance != 100 {
		t.Fatalf("starting balance=%d", cat.Balance)
	}
	if len(cat.Offers) != 2 {
		t.Fatalf("offers=%+v", cat.Offers)
	}
	if cat.Offers[0].SKU != "health_potion" || cat.Offers[0].ItemID != 2001 ||
		cat.Offers[0].Price != 10 || cat.Offers[0].Stock != 100 || cat.Offers[0].BuyLimit != 5 {
		t.Fatalf("offer0=%+v", cat.Offers[0])
	}
	if cat.Offers[0].Sold != 0 || cat.Offers[0].Bought != 0 {
		t.Fatalf("fresh counters: %+v", cat.Offers[0])
	}
	if _, err := svc.List(ctx, "  "); err != ErrEmptyPlayer {
		t.Fatalf("empty player: %v", err)
	}
}

func TestBuySuccessDeductsAndGrants(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 100`, defaultItems(), `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 5}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, inv := openSvc(t, ptr.Load)
	ctx := context.Background()

	res, err := svc.Buy(ctx, "p1", "health_potion", 2)
	if err != nil || res.Paid != 20 || res.Balance != 80 || res.ItemID != 2001 || res.StackQty != 2 {
		t.Fatalf("buy: %+v %v", res, err)
	}
	cat, err := svc.List(ctx, "p1")
	if err != nil || cat.Balance != 80 {
		t.Fatalf("list after buy: %+v %v", cat, err)
	}
	if len(cat.Offers) != 1 || cat.Offers[0].Sold != 2 || cat.Offers[0].Bought != 2 {
		t.Fatalf("counters: %+v", cat.Offers)
	}
	stacks, err := inv.List(ctx, "p1")
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 2 || stacks[0].ItemID != 2001 {
		t.Fatalf("inv: %+v %v", stacks, err)
	}
}

func TestBuyInsufficientCurrency(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 5`, defaultItems(), `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 5}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, inv := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := svc.Buy(ctx, "p1", "health_potion", 1); err != ErrInsufficientCurrency {
		t.Fatalf("want insufficient got %v", err)
	}
	assertUnchanged(t, svc, inv, "p1", 5, 0, 0)
}

func TestBuySoldOut(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 100`, defaultItems(), `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 1, "buy_limit": 5}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, inv := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := svc.Buy(ctx, "p1", "health_potion", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Buy(ctx, "p1", "health_potion", 1); err != ErrSoldOut {
		t.Fatalf("want sold out got %v", err)
	}
	cat, err := svc.List(ctx, "p1")
	if err != nil || cat.Balance != 90 || cat.Offers[0].Sold != 1 || cat.Offers[0].Bought != 1 {
		t.Fatalf("after sold out: %+v %v", cat, err)
	}
	stacks, err := inv.List(ctx, "p1")
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 1 {
		t.Fatalf("inv: %+v %v", stacks, err)
	}
}

func TestBuyOverLimit(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 100`, defaultItems(), `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 1}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, inv := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := svc.Buy(ctx, "p1", "health_potion", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Buy(ctx, "p1", "health_potion", 1); err != ErrBuyLimit {
		t.Fatalf("want buy limit got %v", err)
	}
	cat, err := svc.List(ctx, "p1")
	if err != nil || cat.Balance != 90 || cat.Offers[0].Sold != 1 || cat.Offers[0].Bought != 1 {
		t.Fatalf("after limit: %+v %v", cat, err)
	}
	stacks, err := inv.List(ctx, "p1")
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 1 {
		t.Fatalf("inv: %+v %v", stacks, err)
	}
}

func TestBuyOverflowRollsBack(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 100`, `[
  {"id": 2001, "name": "health_potion", "max_stack": 2}
]`, `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 5}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, inv := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := inv.Grant(ctx, "p1", 2001, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Buy(ctx, "p1", "health_potion", 1); err != inventory.ErrStackOverflow {
		t.Fatalf("want overflow got %v", err)
	}
	assertUnchanged(t, svc, inv, "p1", 100, 0, 2)
}

func TestListBuyOnLegacySnapshotWithoutShop(t *testing.T) {
	tables, err := gencfg.NewTablesFromFiles(cfgtest.FillFiles(t, map[string][]byte{
		"tbglobalconfig.json": []byte(`[
  {
    "min_username_len": 3, "max_username_len": 32, "max_friends": 50,
    "max_mailbox_title_len": 64, "max_mailbox_body_len": 1024, "max_mailbox_messages": 100,
    "default_list_limit": 50, "max_lobby_members": 200, "max_chat_message_len": 256,
    "max_instance_members": 8, "max_rooms_per_process": 64
  }
]`),
		"tbitem.json": []byte(`[{"id": 2001, "name": "health_potion", "max_stack": 99}]`),
	}), gencfg.AllowMissingModuleTables("shop"))
	if err != nil {
		t.Fatal(err)
	}
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(tables)
	svc, _ := openSvc(t, ptr.Load)
	ctx := context.Background()

	cat, err := svc.List(ctx, "p1")
	if err != nil {
		t.Fatalf("list must not panic/fail: %v", err)
	}
	if cat.Balance != 0 || len(cat.Offers) != 0 {
		t.Fatalf("empty catalog: %+v", cat)
	}
	if _, err := svc.Buy(ctx, "p1", "health_potion", 1); err != ErrUnknownSKU {
		t.Fatalf("buy want unknown sku got %v", err)
	}
}

func TestBuyUnknownSKU(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 100`, defaultItems(), `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 5}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, inv := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := svc.Buy(ctx, "p1", "nope", 1); err != ErrUnknownSKU {
		t.Fatalf("want unknown sku got %v", err)
	}
	assertUnchanged(t, svc, inv, "p1", 100, 0, 0)
}

func TestBuyReloadChangesPrice(t *testing.T) {
	dir := writeCfgDir(t, `,
    "starting_currency": 100`, defaultItems(), `[
  {"sku": "health_potion", "item_id": 2001, "price": 10, "stock": 100, "buy_limit": 5}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc, _ := openSvc(t, ptr.Load)
	ctx := context.Background()

	res, err := svc.Buy(ctx, "p1", "health_potion", 1)
	if err != nil || res.Paid != 10 || res.Balance != 90 {
		t.Fatalf("first buy: %+v %v", res, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "tbshop.json"), []byte(`[
  {"sku": "health_potion", "item_id": 2001, "price": 50, "stock": 100, "buy_limit": 5}
]`), 0o644); err != nil {
		t.Fatal(err)
	}
	ptr.Store(loadTables(t, dir))

	res, err = svc.Buy(ctx, "p1", "health_potion", 1)
	if err != nil || res.Paid != 50 || res.Balance != 40 {
		t.Fatalf("after reload: %+v %v", res, err)
	}
	cat, err := svc.List(ctx, "p1")
	if err != nil || cat.Balance != 40 || cat.Offers[0].Price != 50 ||
		cat.Offers[0].Sold != 2 || cat.Offers[0].Bought != 2 {
		t.Fatalf("existing purchases stay: %+v %v", cat, err)
	}
}

func assertUnchanged(t *testing.T, svc *Service, inv *inventory.Service, player string, wantBal, wantSold, wantInv int32) {
	t.Helper()
	ctx := context.Background()
	cat, err := svc.List(ctx, player)
	if err != nil {
		t.Fatal(err)
	}
	if cat.Balance != wantBal {
		t.Fatalf("balance=%d want %d", cat.Balance, wantBal)
	}
	if len(cat.Offers) > 0 && (cat.Offers[0].Sold != wantSold || cat.Offers[0].Bought != wantSold) {
		t.Fatalf("counters: %+v want sold/bought=%d", cat.Offers[0], wantSold)
	}
	stacks, err := inv.List(ctx, player)
	if err != nil {
		t.Fatal(err)
	}
	var got int32
	for _, st := range stacks {
		got += st.Quantity
	}
	if got != wantInv {
		t.Fatalf("inv qty=%d want %d (%+v)", got, wantInv, stacks)
	}
}
