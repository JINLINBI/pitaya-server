package mailbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"gorm.io/gorm"
)

const potionID int32 = 2001

func writeAttachCfg(t *testing.T) string {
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
    "max_rooms_per_process": 64
  }
]`
	items := `[{"id": 2001, "name": "health_potion", "max_stack": 99}]`
	if err := os.WriteFile(filepath.Join(dir, "tbglobalconfig.json"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tbitem.json"), []byte(items), 0o644); err != nil {
		t.Fatal(err)
	}
	shop := `[{"sku":"health_potion","item_id":2001,"price":10,"stock":100,"buy_limit":5}]`
	if err := os.WriteFile(filepath.Join(dir, "tbshop.json"), []byte(shop), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func loadAttachTables(t *testing.T, dir string) *gencfg.Tables {
	t.Helper()
	cfgtest.FillDir(t, dir)
	tables, err := gencfg.NewTables(dir)
	if err != nil {
		t.Fatal(err)
	}
	return tables
}

func openMailInv(t *testing.T) (*Service, *inventory.Service, *gorm.DB) {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Message{}, &inventory.Stack{}); err != nil {
		t.Fatal(err)
	}
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadAttachTables(t, writeAttachCfg(t)))
	cfg := func() *gencfg.Tables { return ptr.Load() }
	inv := inventory.NewService(inventory.NewRepository(gdb), cfg)
	mail := NewService(NewRepository(gdb), cfg, inv, nil)
	return mail, inv, gdb
}

func stackQty(t *testing.T, inv *inventory.Service, playerID string, itemID int32) int32 {
	t.Helper()
	list, err := inv.List(context.Background(), playerID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.ItemID == itemID {
			return s.Quantity
		}
	}
	return 0
}

func TestSendAttachesAndDeducts(t *testing.T) {
	mail, inv, _ := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 10); err != nil {
		t.Fatal(err)
	}

	m, err := mail.Send(ctx, SendInput{
		PlayerID: "p1", SenderID: "p1", Title: "补给", Body: "药水",
		ItemID: potionID, Quantity: 3,
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if m.AttachItemID != potionID || m.AttachQty != 3 || m.AttachClaimed {
		t.Fatalf("attach fields: %+v", m)
	}
	if got := stackQty(t, inv, "p1", potionID); got != 7 {
		t.Fatalf("sender qty want 7 got %d", got)
	}

	list, err := mail.List(ctx, "p1", 10)
	if err != nil || len(list) != 1 || list[0].AttachQty != 3 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
}

func TestSendAttachFailedInsertRollsBackInventory(t *testing.T) {
	mail, inv, gdb := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 10); err != nil {
		t.Fatal(err)
	}

	const hook = "test_fail_mailbox_create"
	if err := gdb.Callback().Create().Before("gorm:create").Register(hook, func(db *gorm.DB) {
		if db.Statement != nil && db.Statement.Table == "mailbox_messages" {
			_ = db.AddError(errors.New("forced mail insert fail"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		gdb.Callback().Create().Remove(hook)
	})

	_, err := mail.Send(ctx, SendInput{
		PlayerID: "p1", SenderID: "p1", Title: "补给", Body: "药水",
		ItemID: potionID, Quantity: 3,
	})
	if err == nil {
		t.Fatal("want send error")
	}
	if got := stackQty(t, inv, "p1", potionID); got != 10 {
		t.Fatalf("item must not disappear: qty=%d err=%v", got, err)
	}
	list, err := mail.List(ctx, "p1", 10)
	if err != nil || len(list) != 0 {
		t.Fatalf("mail must not persist: %+v err=%v", list, err)
	}
}

func TestClaimOnceMovesItem(t *testing.T) {
	mail, inv, _ := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 5); err != nil {
		t.Fatal(err)
	}
	m, err := mail.Send(ctx, SendInput{
		PlayerID: "p2", SenderID: "p1", Title: "礼物", Body: "给你",
		ItemID: potionID, Quantity: 2,
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := stackQty(t, inv, "p1", potionID); got != 3 {
		t.Fatalf("sender after send: %d", got)
	}

	got, err := mail.Claim(ctx, "p2", m.ID)
	if err != nil || got.ItemID != potionID || got.Quantity != 2 || got.StackQty != 2 {
		t.Fatalf("claim: %+v err=%v", got, err)
	}
	if stackQty(t, inv, "p1", potionID) != 3 {
		t.Fatalf("sender must stay at 3")
	}
	if stackQty(t, inv, "p2", potionID) != 2 {
		t.Fatalf("recipient qty want 2")
	}

	list, err := mail.List(ctx, "p2", 10)
	if err != nil || len(list) != 1 || !list[0].AttachClaimed {
		t.Fatalf("claimed flag: %+v err=%v", list, err)
	}
}

func TestClaimTwiceDoesNotGrantTwice(t *testing.T) {
	mail, inv, _ := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 4); err != nil {
		t.Fatal(err)
	}
	m, err := mail.Send(ctx, SendInput{
		PlayerID: "p2", SenderID: "p1", Title: "礼物", Body: "给你",
		ItemID: potionID, Quantity: 4,
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if _, err := mail.Claim(ctx, "p2", m.ID); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if _, err := mail.Claim(ctx, "p2", m.ID); err != ErrAlreadyClaimed {
		t.Fatalf("second claim want ErrAlreadyClaimed got %v", err)
	}
	if got := stackQty(t, inv, "p2", potionID); got != 4 {
		t.Fatalf("double claim must not grant twice, qty=%d", got)
	}
}

func TestClaimNoAttachmentFailsCleanly(t *testing.T) {
	mail, _, _ := openMailInv(t)
	ctx := context.Background()
	m, err := mail.Send(ctx, SendInput{PlayerID: "p1", Title: "通知", Body: "无附件"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if _, err := mail.Claim(ctx, "p1", m.ID); err != ErrNoAttachment {
		t.Fatalf("want ErrNoAttachment got %v", err)
	}
	if _, err := mail.Claim(ctx, "p1", 9999); err != ErrNotFound {
		t.Fatalf("want ErrNotFound got %v", err)
	}
	if _, err := mail.Claim(ctx, "p2", m.ID); err != ErrNotFound {
		t.Fatalf("other player want ErrNotFound got %v", err)
	}
}

func TestSendAttachUnknownOrNotEnough(t *testing.T) {
	mail, inv, _ := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := mail.Send(ctx, SendInput{
		PlayerID: "p1", Title: "t", Body: "b", ItemID: 9999, Quantity: 1,
	}); err != inventory.ErrUnknownItem {
		t.Fatalf("unknown item: %v", err)
	}
	if _, err := mail.Send(ctx, SendInput{
		PlayerID: "p1", Title: "t", Body: "b", ItemID: potionID, Quantity: 3,
	}); err != inventory.ErrNotEnough {
		t.Fatalf("not enough: %v", err)
	}
	if _, err := mail.Send(ctx, SendInput{
		PlayerID: "p1", Title: "t", Body: "b", ItemID: potionID, Quantity: 0,
	}); err != ErrInvalidAttach {
		t.Fatalf("qty 0: %v", err)
	}
	if got := stackQty(t, inv, "p1", potionID); got != 2 {
		t.Fatalf("inventory must be unchanged, qty=%d", got)
	}
}

func TestSendAttachRejectsQtyAboveMaxStack(t *testing.T) {
	mail, inv, _ := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 99); err != nil {
		t.Fatal(err)
	}
	if _, err := mail.Send(ctx, SendInput{
		PlayerID: "p1", Title: "t", Body: "b", ItemID: potionID, Quantity: 100,
	}); err != inventory.ErrStackOverflow {
		t.Fatalf("want ErrStackOverflow got %v", err)
	}
	if got := stackQty(t, inv, "p1", potionID); got != 99 {
		t.Fatalf("inventory must be unchanged, qty=%d", got)
	}
	list, err := mail.List(ctx, "p1", 10)
	if err != nil || len(list) != 0 {
		t.Fatalf("mail must not persist: %+v err=%v", list, err)
	}
	m, err := mail.Send(ctx, SendInput{
		PlayerID: "p1", Title: "t", Body: "b", ItemID: potionID, Quantity: 99,
	})
	if err != nil || m.AttachQty != 99 {
		t.Fatalf("qty == max_stack should send: %+v err=%v", m, err)
	}
}

func TestClaimOverflowKeepsUnclaimed(t *testing.T) {
	mail, inv, _ := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 1); err != nil {
		t.Fatal(err)
	}
	m, err := mail.Send(ctx, SendInput{
		PlayerID: "p2", SenderID: "p1", Title: "礼物", Body: "给你",
		ItemID: potionID, Quantity: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inv.Grant(ctx, "p2", potionID, 99); err != nil {
		t.Fatal(err)
	}
	if _, err := mail.Claim(ctx, "p2", m.ID); err != inventory.ErrStackOverflow {
		t.Fatalf("want overflow got %v", err)
	}
	list, err := mail.List(ctx, "p2", 10)
	if err != nil || len(list) != 1 || list[0].AttachClaimed {
		t.Fatalf("must remain unclaimed: %+v err=%v", list, err)
	}
	if got := stackQty(t, inv, "p2", potionID); got != 99 {
		t.Fatalf("recipient stack want 99 got %d", got)
	}
}

func TestPlainMailWithoutInventoryAttachClaimFail(t *testing.T) {
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Message{}); err != nil {
		t.Fatal(err)
	}
	mail := NewService(NewRepository(gdb), nil, nil, nil)
	ctx := context.Background()

	plain, err := mail.SendFromPlayer(ctx, SendInput{PlayerID: "p1", SenderID: "p1", Title: "通知", Body: "无附件"})
	if err != nil || plain.ID == 0 {
		t.Fatalf("plain send: %+v err=%v", plain, err)
	}
	list, err := mail.List(ctx, "p1", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	if err := mail.MarkRead(ctx, "p1", plain.ID); err != nil {
		t.Fatalf("markread: %v", err)
	}

	if _, err := mail.SendFromPlayer(ctx, SendInput{
		PlayerID: "p1", SenderID: "p1", Title: "补给", Body: "药水",
		ItemID: potionID, Quantity: 1,
	}); !errors.Is(err, ErrInventoryUnavailable) {
		t.Fatalf("attach send want ErrInventoryUnavailable got %v", err)
	}
	if _, err := mail.Claim(ctx, "p1", plain.ID); !errors.Is(err, ErrInventoryUnavailable) {
		t.Fatalf("claim without inventory want ErrInventoryUnavailable got %v", err)
	}

	// 已有附件邮件在背包关闭后领取也必须失败，不得当成成功。
	withInv, inv, _ := openMailInv(t)
	if _, err := inv.Grant(ctx, "p1", potionID, 1); err != nil {
		t.Fatal(err)
	}
	attached, err := withInv.SendFromPlayer(ctx, SendInput{
		PlayerID: "p1", SenderID: "p1", Title: "补给", Body: "药水",
		ItemID: potionID, Quantity: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	withInv.inv = nil
	if _, err := withInv.Claim(ctx, "p1", attached.ID); !errors.Is(err, ErrInventoryUnavailable) {
		t.Fatalf("attach claim without inventory want ErrInventoryUnavailable got %v", err)
	}
}

func TestConcurrentClaimOnlyOnce(t *testing.T) {
	mail, inv, _ := openMailInv(t)
	ctx := context.Background()
	if _, err := inv.Grant(ctx, "p1", potionID, 5); err != nil {
		t.Fatal(err)
	}
	m, err := mail.Send(ctx, SendInput{
		PlayerID: "p2", SenderID: "p1", Title: "礼物", Body: "给你",
		ItemID: potionID, Quantity: 5,
	})
	if err != nil {
		t.Fatal(err)
	}

	const n = 8
	var wg sync.WaitGroup
	errCh := make(chan error, n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			_, err := mail.Claim(ctx, "p2", m.ID)
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)
	ok, claimed := 0, 0
	for err := range errCh {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrAlreadyClaimed):
			claimed++
		default:
			t.Fatalf("unexpected claim err: %v", err)
		}
	}
	if ok != 1 || claimed != n-1 {
		t.Fatalf("want 1 success %d already-claimed, got ok=%d claimed=%d", n-1, ok, claimed)
	}
	if got := stackQty(t, inv, "p2", potionID); got != 5 {
		t.Fatalf("qty want 5 got %d", got)
	}
}
