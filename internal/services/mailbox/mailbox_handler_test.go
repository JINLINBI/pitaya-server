package mailbox

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	invdomain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func TestMailboxHandlerSendListRequiresBind(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, nil, nil)})

	unauth, err := h.Send(handlertest.Unbound(), &SendReq{Title: "hi", Body: "there"})
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound send: %+v err=%v", unauth, err)
	}

	ctx := handlertest.Bound("player-1")
	sent, err := h.Send(ctx, &SendReq{Title: "欢迎", Body: "你好"})
	if err != nil || sent.Code != 200 || sent.ID == 0 {
		t.Fatalf("send: %+v err=%v", sent, err)
	}

	list, err := h.List(ctx)
	if err != nil || list.Code != 200 || len(list.Messages) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	if list.Messages[0].Title != "欢迎" {
		t.Fatalf("list title: %+v", list.Messages[0])
	}

	other, err := h.List(handlertest.Bound("player-2"))
	if err != nil || other.Code != 200 || len(other.Messages) != 0 {
		t.Fatalf("other player should not see mail: %+v err=%v", other, err)
	}

	missing, err := h.List(context.Background())
	if err != nil || missing.Code != 401 {
		t.Fatalf("missing session: %+v err=%v", missing, err)
	}
}

func handlerWithInv(t *testing.T) (*Handler, *invdomain.Service) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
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
	tables, err := gencfg.NewTables(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(tables)
	cfg := func() *gencfg.Tables { return ptr.Load() }
	inv := invdomain.NewService(st.Inventory, cfg)
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, cfg, inv)})
	return h, inv
}

func TestMailboxHandlerAttachClaim(t *testing.T) {
	h, inv := handlerWithInv(t)
	ctx := handlertest.Bound("player-1")

	unauth, err := h.Claim(handlertest.Unbound(), &ClaimReq{ID: 1})
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound claim: %+v err=%v", unauth, err)
	}

	if _, err := inv.Grant(ctx, "player-1", 2001, 10); err != nil {
		t.Fatal(err)
	}
	sent, err := h.Send(ctx, &SendReq{Title: "补给", Body: "药水", ItemID: 2001, Quantity: 4})
	if err != nil || sent.Code != 200 || sent.ID == 0 {
		t.Fatalf("send attach: %+v err=%v", sent, err)
	}

	list, err := h.List(ctx)
	if err != nil || list.Code != 200 || len(list.Messages) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	mv := list.Messages[0]
	if mv.ItemID != 2001 || mv.Quantity != 4 || mv.Claimed {
		t.Fatalf("view: %+v", mv)
	}

	stacks, err := inv.List(ctx, "player-1")
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 6 {
		t.Fatalf("after send stacks=%+v err=%v", stacks, err)
	}

	claimed, err := h.Claim(ctx, &ClaimReq{ID: sent.ID})
	if err != nil || claimed.Code != 200 || claimed.ItemID != 2001 || claimed.Quantity != 4 {
		t.Fatalf("claim: %+v err=%v", claimed, err)
	}
	dup, err := h.Claim(ctx, &ClaimReq{ID: sent.ID})
	if err != nil || dup.Code != 409 {
		t.Fatalf("double claim: %+v err=%v", dup, err)
	}
	stacks, err = inv.List(ctx, "player-1")
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 10 {
		t.Fatalf("after claim stacks=%+v err=%v", stacks, err)
	}

	plain, err := h.Send(ctx, &SendReq{Title: "通知", Body: "无附件"})
	if err != nil || plain.Code != 200 {
		t.Fatalf("plain send: %+v err=%v", plain, err)
	}
	none, err := h.Claim(ctx, &ClaimReq{ID: plain.ID})
	if err != nil || none.Code != 400 || none.Msg != "no attachment" {
		t.Fatalf("no attach claim: %+v err=%v", none, err)
	}

	other, err := h.Claim(handlertest.Bound("player-2"), &ClaimReq{ID: sent.ID})
	if err != nil || other.Code != 404 {
		t.Fatalf("other player claim: %+v err=%v", other, err)
	}
}
