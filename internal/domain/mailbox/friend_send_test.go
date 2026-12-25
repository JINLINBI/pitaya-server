package mailbox

import (
	"context"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func openMailFriends(t *testing.T) (*Service, *friends.Service, *inventory.Service) {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Message{}, &friends.Friendship{}, &inventory.Stack{}); err != nil {
		t.Fatal(err)
	}
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadAttachTables(t, writeAttachCfg(t)))
	cfg := func() *gencfg.Tables { return ptr.Load() }
	fr := friends.NewService(friends.NewRepository(gdb), cfg)
	inv := inventory.NewService(inventory.NewRepository(gdb), cfg)
	mail := NewService(NewRepository(gdb), cfg, inv, fr)
	return mail, fr, inv
}

func TestSendFromPlayerRejectsWhenFriendsMissing(t *testing.T) {
	mail, _, _ := openMailFriends(t)
	mail.friends = nil
	ctx := context.Background()

	self, err := mail.SendFromPlayer(ctx, SendInput{PlayerID: "p1", SenderID: "p1", Title: "自测", Body: "给自己"})
	if err != nil || self.PlayerID != "p1" {
		t.Fatalf("self send: %+v err=%v", self, err)
	}
	if _, err := mail.SendFromPlayer(ctx, SendInput{PlayerID: "p2", SenderID: "p1", Title: "他人", Body: "x"}); err != ErrFriendsUnavailable {
		t.Fatalf("player send to other without friends want ErrFriendsUnavailable got %v", err)
	}
	// 系统投递仍走 Send：nil friends 不校验好友。
	sys, err := mail.Send(ctx, SendInput{PlayerID: "p2", SenderID: "system", Title: "系统", Body: "x"})
	if err != nil || sys.PlayerID != "p2" {
		t.Fatalf("system send: %+v err=%v", sys, err)
	}
}

func TestSendSelfAndFriendGate(t *testing.T) {
	mail, fr, _ := openMailFriends(t)
	ctx := context.Background()

	self, err := mail.Send(ctx, SendInput{PlayerID: "p1", SenderID: "p1", Title: "自测", Body: "给自己"})
	if err != nil || self.PlayerID != "p1" {
		t.Fatalf("self send: %+v err=%v", self, err)
	}

	if _, err := fr.Request(ctx, "p1", "p2"); err != nil {
		t.Fatal(err)
	}
	if _, err := mail.Send(ctx, SendInput{PlayerID: "p2", SenderID: "p1", Title: "申请中", Body: "x"}); err != ErrNotFriend {
		t.Fatalf("pending want ErrNotFriend got %v", err)
	}

	if err := fr.Accept(ctx, "p2", "p1"); err != nil {
		t.Fatal(err)
	}
	got, err := mail.Send(ctx, SendInput{PlayerID: "p2", SenderID: "p1", Title: "你好", Body: "好友"})
	if err != nil || got.PlayerID != "p2" {
		t.Fatalf("friend send: %+v err=%v", got, err)
	}
	list, err := mail.List(ctx, "p2", 10)
	if err != nil || len(list) != 1 || list[0].Title != "你好" {
		t.Fatalf("friend inbox: %+v err=%v", list, err)
	}

	if _, err := mail.Send(ctx, SendInput{PlayerID: "p3", SenderID: "p1", Title: "陌生人", Body: "x"}); err != ErrNotFriend {
		t.Fatalf("stranger want ErrNotFriend got %v", err)
	}
	if _, err := mail.Send(ctx, SendInput{PlayerID: "nobody", SenderID: "p1", Title: "未知", Body: "x"}); err != ErrNotFriend {
		t.Fatalf("unknown want ErrNotFriend got %v", err)
	}
}

func TestSendFriendAttachThenClaim(t *testing.T) {
	mail, fr, inv := openMailFriends(t)
	ctx := context.Background()
	if _, err := fr.Request(ctx, "p1", "p2"); err != nil {
		t.Fatal(err)
	}
	if err := fr.Accept(ctx, "p2", "p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := inv.Grant(ctx, "p1", potionID, 10); err != nil {
		t.Fatal(err)
	}

	if _, err := mail.Send(ctx, SendInput{
		PlayerID: "p3", SenderID: "p1", Title: "失败", Body: "陌生人",
		ItemID: potionID, Quantity: 3,
	}); err != ErrNotFriend {
		t.Fatalf("stranger attach: %v", err)
	}
	if got := stackQty(t, inv, "p1", potionID); got != 10 {
		t.Fatalf("failed send must not lose item, qty=%d", got)
	}

	m, err := mail.Send(ctx, SendInput{
		PlayerID: "p2", SenderID: "p1", Title: "礼物", Body: "药水",
		ItemID: potionID, Quantity: 3,
	})
	if err != nil {
		t.Fatalf("friend attach: %v", err)
	}
	if got := stackQty(t, inv, "p1", potionID); got != 7 {
		t.Fatalf("sender qty want 7 got %d", got)
	}

	claimed, err := mail.Claim(ctx, "p2", m.ID)
	if err != nil || claimed.ItemID != potionID || claimed.Quantity != 3 {
		t.Fatalf("claim: %+v err=%v", claimed, err)
	}
	if stackQty(t, inv, "p1", potionID) != 7 {
		t.Fatalf("sender must stay at 7")
	}
	if stackQty(t, inv, "p2", potionID) != 3 {
		t.Fatalf("recipient qty want 3")
	}
}
