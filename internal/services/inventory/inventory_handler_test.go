package inventory

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

const (
	player1ID = "1"
	player2ID = "2"
)

func handlerWithInventory(t *testing.T, allowGrant bool) *Handler {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, player1ID, player2ID)
	dir := t.TempDir()
	global := `[
  {
    "min_username_len": 3, "max_username_len": 32, "max_friends": 50,
    "max_mailbox_title_len": 64, "max_mailbox_body_len": 1024, "max_mailbox_messages": 100,
    "default_list_limit": 50, "max_lobby_members": 200, "max_chat_message_len": 256,
    "max_instance_members": 8, "max_rooms_per_process": 64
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
	return New(Deps{Inventory: domain.NewService(st.Inventory, cfg), AllowClientGrant: allowGrant})
}

func TestInventoryHandlerRequiresBindGrantListConsume(t *testing.T) {
	h := handlerWithInventory(t, true)

	if resp, err := h.Grant(handlertest.Unbound(), &GrantReq{ItemID: 2001, Quantity: 2}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound grant: %+v err=%v", resp, err)
	}
	if resp, err := h.List(handlertest.Unbound()); err != nil || resp.Code != 401 {
		t.Fatalf("unbound list: %+v err=%v", resp, err)
	}
	if resp, err := h.Consume(handlertest.Unbound(), &ConsumeReq{ItemID: 2001, Quantity: 1}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound consume: %+v err=%v", resp, err)
	}

	ctx := handlertest.Bound(player1ID)
	granted, err := h.Grant(ctx, &GrantReq{ItemID: 2001, Quantity: 4})
	if err != nil || granted.Code != 200 || granted.Quantity != 4 {
		t.Fatalf("grant: %+v err=%v", granted, err)
	}
	listed, err := h.List(ctx)
	if err != nil || listed.Code != 200 || len(listed.Stacks) != 1 || listed.Stacks[0].Quantity != 4 {
		t.Fatalf("list: %+v err=%v", listed, err)
	}
	other, err := h.List(handlertest.Bound(player2ID))
	if err != nil || other.Code != 200 || len(other.Stacks) != 0 {
		t.Fatalf("other player: %+v err=%v", other, err)
	}
	consumed, err := h.Consume(ctx, &ConsumeReq{ItemID: 2001, Quantity: 1})
	if err != nil || consumed.Code != 200 || consumed.Quantity != 3 {
		t.Fatalf("consume: %+v err=%v", consumed, err)
	}
}

func TestInventoryHandlerGrantDisabled(t *testing.T) {
	h := handlerWithInventory(t, false)
	resp, err := h.Grant(handlertest.Bound(player1ID), &GrantReq{ItemID: 2001, Quantity: 1})
	if err != nil || resp.Code != 403 || resp.Msg != "client grant disabled" {
		t.Fatalf("grant disabled: %+v err=%v", resp, err)
	}
	listed, err := h.List(handlertest.Bound(player1ID))
	if err != nil || listed.Code != 200 || len(listed.Stacks) != 0 {
		t.Fatalf("list after disabled grant: %+v err=%v", listed, err)
	}
}

func TestInventoryHandlerRejectsDisabledAccount(t *testing.T) {
	h := handlerWithInventory(t, true)
	handlertest.UseDisabledAccounts(t, player1ID)
	ctx := handlertest.Bound(player1ID)
	handlertest.DisabledCheck(t, "grant")(h.Grant(ctx, &GrantReq{ItemID: 2001, Quantity: 1}))
	handlertest.DisabledCheck(t, "list")(h.List(ctx))
	handlertest.DisabledCheck(t, "consume")(h.Consume(ctx, &ConsumeReq{ItemID: 2001, Quantity: 1}))
}
