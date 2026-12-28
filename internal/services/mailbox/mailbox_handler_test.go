package mailbox

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
	acctdomain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	friendsdomain "github.com/JINLINBI/pitaya-server/internal/domain/friends"
	invdomain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

const (
	player1ID  = "1"
	player2ID  = "2"
	strangerID = "3"
)

func TestMailboxHandlerSendListRequiresBind(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, player1ID, player2ID, strangerID)
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, nil, nil, nil)})

	unauth, err := h.Send(handlertest.Unbound(), &SendReq{Title: "hi", Body: "there"})
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound send: %+v err=%v", unauth, err)
	}

	ctx := handlertest.Bound(player1ID)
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

	other, err := h.List(handlertest.Bound(player2ID))
	if err != nil || other.Code != 200 || len(other.Messages) != 0 {
		t.Fatalf("other player should not see mail: %+v err=%v", other, err)
	}

	missing, err := h.List(context.Background())
	if err != nil || missing.Code != 401 {
		t.Fatalf("missing session: %+v err=%v", missing, err)
	}

	unread, err := h.MarkRead(handlertest.Unbound(), &MarkReadReq{ID: sent.ID})
	if err != nil || unread.Code != 401 {
		t.Fatalf("unbound markread: %+v err=%v", unread, err)
	}
	marked, err := h.MarkRead(ctx, &MarkReadReq{ID: sent.ID})
	if err != nil || marked.Code != 200 {
		t.Fatalf("markread: %+v err=%v", marked, err)
	}
	after, err := h.List(ctx)
	if err != nil || after.Code != 200 || len(after.Messages) != 1 || !after.Messages[0].Read {
		t.Fatalf("list after markread: %+v err=%v", after, err)
	}
}

func handlerWithInv(t *testing.T) (*Handler, *invdomain.Service) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, player1ID, player2ID, strangerID)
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
	inv := invdomain.NewService(st.Inventory, cfg)
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, cfg, inv, nil)})
	return h, inv
}

func TestMailboxHandlerAttachClaim(t *testing.T) {
	h, inv := handlerWithInv(t)
	ctx := handlertest.Bound(player1ID)

	unauth, err := h.Claim(handlertest.Unbound(), &ClaimReq{ID: 1})
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound claim: %+v err=%v", unauth, err)
	}

	if _, err := inv.Grant(ctx, player1ID, 2001, 10); err != nil {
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

	stacks, err := inv.List(ctx, player1ID)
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
	stacks, err = inv.List(ctx, player1ID)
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

	other, err := h.Claim(handlertest.Bound(player2ID), &ClaimReq{ID: sent.ID})
	if err != nil || other.Code != 404 {
		t.Fatalf("other player claim: %+v err=%v", other, err)
	}
}

func handlerWithFriendsInv(t *testing.T) (*Handler, *invdomain.Service, *friendsdomain.Service) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, player1ID, player2ID, strangerID)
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
	fr := friendsdomain.NewService(st.Friends, cfg)
	inv := invdomain.NewService(st.Inventory, cfg)
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, cfg, inv, fr)})
	return h, inv, fr
}

func TestMailboxHandlerSendToFriend(t *testing.T) {
	h, inv, fr := handlerWithFriendsInv(t)
	alice := handlertest.Bound(player1ID)
	bob := handlertest.Bound(player2ID)
	ctx := alice

	selfDefault, err := h.Send(ctx, &SendReq{Title: "自测", Body: "缺省自己"})
	if err != nil || selfDefault.Code != 200 {
		t.Fatalf("self default: %+v err=%v", selfDefault, err)
	}
	selfExplicit, err := h.Send(ctx, &SendReq{Recipient: player1ID, Title: "自测", Body: "显式自己"})
	if err != nil || selfExplicit.Code != 200 {
		t.Fatalf("self explicit: %+v err=%v", selfExplicit, err)
	}

	if _, err := fr.Request(ctx, player1ID, player2ID); err != nil {
		t.Fatal(err)
	}
	pending, err := h.Send(ctx, &SendReq{Recipient: player2ID, Title: "申请中", Body: "x"})
	if err != nil || pending.Code != 403 || pending.Msg != "not friends" {
		t.Fatalf("pending: %+v err=%v", pending, err)
	}

	stranger, err := h.Send(ctx, &SendReq{Recipient: strangerID, Title: "陌生人", Body: "x"})
	if err != nil || stranger.Code != 403 || stranger.Msg != "not friends" {
		t.Fatalf("stranger: %+v err=%v", stranger, err)
	}

	if err := fr.Accept(ctx, player2ID, player1ID); err != nil {
		t.Fatal(err)
	}
	plain, err := h.Send(ctx, &SendReq{Recipient: player2ID, Title: "你好", Body: "好友"})
	if err != nil || plain.Code != 200 || plain.ID == 0 {
		t.Fatalf("friend send: %+v err=%v", plain, err)
	}
	bobList, err := h.List(bob)
	if err != nil || bobList.Code != 200 || len(bobList.Messages) != 1 || bobList.Messages[0].Title != "你好" {
		t.Fatalf("bob list: %+v err=%v", bobList, err)
	}

	if _, err := inv.Grant(ctx, player1ID, 2001, 10); err != nil {
		t.Fatal(err)
	}
	failAttach, err := h.Send(ctx, &SendReq{Recipient: strangerID, Title: "失败", Body: "x", ItemID: 2001, Quantity: 4})
	if err != nil || failAttach.Code != 403 {
		t.Fatalf("stranger attach: %+v err=%v", failAttach, err)
	}
	stacks, err := inv.List(ctx, player1ID)
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 10 {
		t.Fatalf("failed send must keep item: %+v err=%v", stacks, err)
	}

	sent, err := h.Send(ctx, &SendReq{Recipient: player2ID, Title: "补给", Body: "药水", ItemID: 2001, Quantity: 4})
	if err != nil || sent.Code != 200 {
		t.Fatalf("friend attach: %+v err=%v", sent, err)
	}
	stacks, err = inv.List(ctx, player1ID)
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 6 {
		t.Fatalf("sender after attach: %+v err=%v", stacks, err)
	}
	claimed, err := h.Claim(bob, &ClaimReq{ID: sent.ID})
	if err != nil || claimed.Code != 200 || claimed.ItemID != 2001 || claimed.Quantity != 4 {
		t.Fatalf("bob claim: %+v err=%v", claimed, err)
	}
	stacks, err = inv.List(ctx, player2ID)
	if err != nil || len(stacks) != 1 || stacks[0].Quantity != 4 {
		t.Fatalf("bob stacks: %+v err=%v", stacks, err)
	}
	aliceClaim, err := h.Claim(alice, &ClaimReq{ID: sent.ID})
	if err != nil || aliceClaim.Code != 404 {
		t.Fatalf("sender must not claim recipient mail: %+v err=%v", aliceClaim, err)
	}
}

func TestMailboxHandlerWithoutInventory(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, player1ID, player2ID, strangerID)
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, nil, nil, nil)})
	ctx := handlertest.Bound(player1ID)

	sent, err := h.Send(ctx, &SendReq{Title: "通知", Body: "无附件"})
	if err != nil || sent.Code != 200 || sent.ID == 0 {
		t.Fatalf("plain send: %+v err=%v", sent, err)
	}
	list, err := h.List(ctx)
	if err != nil || list.Code != 200 || len(list.Messages) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	marked, err := h.MarkRead(ctx, &MarkReadReq{ID: sent.ID})
	if err != nil || marked.Code != 200 {
		t.Fatalf("markread: %+v err=%v", marked, err)
	}

	attach, err := h.Send(ctx, &SendReq{Title: "补给", Body: "药水", ItemID: 2001, Quantity: 1})
	if err != nil || attach.Code == 200 {
		t.Fatalf("attach send must fail closed: %+v err=%v", attach, err)
	}
	if attach.Msg != "inventory unavailable" {
		t.Fatalf("attach send msg: %+v", attach)
	}

	claimed, err := h.Claim(ctx, &ClaimReq{ID: sent.ID})
	if err != nil || claimed.Code == 200 {
		t.Fatalf("claim must fail closed without inventory: %+v err=%v", claimed, err)
	}
	if claimed.Msg != "inventory unavailable" {
		t.Fatalf("claim msg: %+v", claimed)
	}

	stInv, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tbglobalconfig.json"), []byte(`[{
    "min_username_len": 3, "max_username_len": 32, "max_friends": 50,
    "max_mailbox_title_len": 64, "max_mailbox_body_len": 1024, "max_mailbox_messages": 100,
    "default_list_limit": 50, "max_lobby_members": 200, "max_chat_message_len": 256,
    "max_instance_members": 8, "max_rooms_per_process": 64
  }]`), 0o644); err != nil {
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
	inv := invdomain.NewService(stInv.Inventory, cfg)
	hInv := New(Deps{Mailbox: domain.NewService(stInv.Mailbox, cfg, inv, nil)})
	if _, err := inv.Grant(context.Background(), player1ID, 2001, 1); err != nil {
		t.Fatal(err)
	}
	attached, err := hInv.Send(ctx, &SendReq{Title: "补给", Body: "药水", ItemID: 2001, Quantity: 1})
	if err != nil || attached.Code != 200 {
		t.Fatalf("attach send with inventory: %+v err=%v", attached, err)
	}
	hOff := New(Deps{Mailbox: domain.NewService(stInv.Mailbox, cfg, nil, nil)})
	attachClaim, err := hOff.Claim(ctx, &ClaimReq{ID: attached.ID})
	if err != nil || attachClaim.Code == 200 {
		t.Fatalf("attach claim must fail closed without inventory: %+v err=%v", attachClaim, err)
	}
	if attachClaim.Msg != "inventory unavailable" {
		t.Fatalf("attach claim msg: %+v", attachClaim)
	}
}

func TestMailboxHandlerWithoutFriends(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, player1ID, player2ID, strangerID)
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, nil, nil, nil)})
	alice := handlertest.Bound(player1ID)

	self, err := h.Send(alice, &SendReq{Title: "自测", Body: "给自己"})
	if err != nil || self.Code != 200 || self.ID == 0 {
		t.Fatalf("self send: %+v err=%v", self, err)
	}
	explicit, err := h.Send(alice, &SendReq{Recipient: player1ID, Title: "自测", Body: "显式自己"})
	if err != nil || explicit.Code != 200 {
		t.Fatalf("explicit self: %+v err=%v", explicit, err)
	}

	other, err := h.Send(alice, &SendReq{Recipient: player2ID, Title: "他人", Body: "x"})
	if err != nil || other.Code != 403 || other.Msg != "friends unavailable" {
		t.Fatalf("send to other without friends: %+v err=%v", other, err)
	}
	bob, err := h.List(handlertest.Bound(player2ID))
	if err != nil || bob.Code != 200 || len(bob.Messages) != 0 {
		t.Fatalf("rejected send must not deliver: %+v err=%v", bob, err)
	}
}

type failAccountGate struct{}

func (failAccountGate) EnsureBindable(context.Context, string) error {
	return acctdomain.ErrAccountLookup
}

func mailboxAccountFixture(t *testing.T) (*Handler, *acctdomain.Service, *store.Store) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	accounts := acctdomain.NewService(st.Accounts, auth.NewJWT("test-secret-16ch", 0), func() *gencfg.Tables { return nil })
	sessionx.SetAccountGate(sessionx.LocalAccounts{Accounts: accounts})
	t.Cleanup(func() { sessionx.SetAccountGate(nil) })
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, nil, nil, nil)})
	return h, accounts, st
}

func TestMailboxListBoundThenDisabledRejected(t *testing.T) {
	h, accounts, st := mailboxAccountFixture(t)
	reg, err := accounts.Register(context.Background(), "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	ctx := handlertest.Bound(reg.PlayerID)
	ok, err := h.List(ctx)
	if err != nil || ok.Code != 200 {
		t.Fatalf("enabled list: %+v err=%v", ok, err)
	}
	if err := st.DB.Model(&acctdomain.Entity{}).Where("id = ?", reg.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	denied, err := h.List(ctx)
	if err != nil || denied.Code != 403 || denied.Msg != "account disabled" {
		t.Fatalf("bound then disabled: %+v err=%v", denied, err)
	}
}

func TestMailboxListBoundThenMissingRejected(t *testing.T) {
	h, accounts, st := mailboxAccountFixture(t)
	reg, err := accounts.Register(context.Background(), "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	ctx := handlertest.Bound(reg.PlayerID)
	ok, err := h.List(ctx)
	if err != nil || ok.Code != 200 {
		t.Fatalf("enabled list: %+v err=%v", ok, err)
	}
	if err := st.DB.Where("id = ?", reg.PlayerID).Delete(&acctdomain.Entity{}).Error; err != nil {
		t.Fatal(err)
	}
	denied, err := h.List(ctx)
	if err != nil || denied.Code != 401 || denied.Msg != "account not found" {
		t.Fatalf("bound then missing: %+v err=%v", denied, err)
	}
}

func TestMailboxListLookupFailureRejected(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	sessionx.SetAccountGate(failAccountGate{})
	t.Cleanup(func() { sessionx.SetAccountGate(nil) })
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, nil, nil, nil)})
	denied, err := h.List(handlertest.Bound("1"))
	if err != nil || denied.Code != 503 || denied.Msg != "account lookup failed" {
		t.Fatalf("lookup failure: %+v err=%v", denied, err)
	}
}

func TestMailboxListEnabledAccountAllowed(t *testing.T) {
	h, accounts, _ := mailboxAccountFixture(t)
	reg, err := accounts.Register(context.Background(), "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	list, err := h.List(handlertest.Bound(reg.PlayerID))
	if err != nil || list.Code != 200 {
		t.Fatalf("enabled account: %+v err=%v", list, err)
	}
}

func TestMailboxHandlerRejectsDisabledAccount(t *testing.T) {
	h, _ := handlerWithInv(t)
	handlertest.UseDisabledAccounts(t, player1ID)
	ctx := handlertest.Bound(player1ID)
	handlertest.DisabledCheck(t, "send")(h.Send(ctx, &SendReq{Title: "hi", Body: "there"}))
	handlertest.DisabledCheck(t, "list")(h.List(ctx))
	handlertest.DisabledCheck(t, "markread")(h.MarkRead(ctx, &MarkReadReq{ID: 1}))
	handlertest.DisabledCheck(t, "claim")(h.Claim(ctx, &ClaimReq{ID: 1}))
}
