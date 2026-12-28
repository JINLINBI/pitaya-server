package inventory

import (
	"context"
	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func openSvc(t *testing.T, cfg func() *gencfg.Tables) *Service {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Stack{}); err != nil {
		t.Fatal(err)
	}
	return NewService(NewRepository(gdb), cfg)
}

func writeCfgDir(t *testing.T, itemJSON string) string {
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
	if err := os.WriteFile(filepath.Join(dir, "tbglobalconfig.json"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tbitem.json"), []byte(itemJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	shop := `[{"sku":"health_potion","item_id":2001,"price":10,"stock":100,"buy_limit":5}]`
	if err := os.WriteFile(filepath.Join(dir, "tbshop.json"), []byte(shop), 0o644); err != nil {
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

func TestGrantListConsume(t *testing.T) {
	dir := writeCfgDir(t, `[
  {"id": 2001, "name": "health_potion", "max_stack": 99},
  {"id": 2002, "name": "mana_potion", "max_stack": 50}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := svc.Grant(ctx, "p1", 9999, 1); err != ErrUnknownItem {
		t.Fatalf("unknown: %v", err)
	}
	st, err := svc.Grant(ctx, "p1", 2001, 10)
	if err != nil || st.Quantity != 10 {
		t.Fatalf("grant: %+v %v", st, err)
	}
	if _, err := svc.Grant(ctx, "p1", 2001, 90); err != ErrStackOverflow {
		t.Fatalf("overflow want ErrStackOverflow got %v", err)
	}
	list, err := svc.List(ctx, "p1")
	if err != nil || len(list) != 1 || list[0].Quantity != 10 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	st, err = svc.Consume(ctx, "p1", 2001, 3)
	if err != nil || st.Quantity != 7 {
		t.Fatalf("consume: %+v %v", st, err)
	}
	if _, err := svc.Consume(ctx, "p1", 2001, 100); err != ErrNotEnough {
		t.Fatalf("not enough: %v", err)
	}
}

func TestConcurrentFirstGrantsAccumulate(t *testing.T) {
	dir := writeCfgDir(t, `[{"id": 2001, "name": "health_potion", "max_stack": 99}]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc := openSvc(t, ptr.Load)
	ctx := context.Background()

	const n = 20
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			_, err := svc.Grant(ctx, "p1", 2001, 1)
			errCh <- err
		}()
	}
	ok := 0
	for i := 0; i < n; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("grant: %v", err)
		}
		ok++
	}
	list, err := svc.List(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Quantity != int32(n) {
		t.Fatalf("want qty=%d got %+v (ok=%d)", n, list, ok)
	}
}

func TestGrantInt32OverflowRejected(t *testing.T) {
	dir := writeCfgDir(t, `[{"id": 2001, "name": "health_potion", "max_stack": 99}]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := svc.Grant(ctx, "p1", 2001, 1); err != nil {
		t.Fatal(err)
	}
	// 客户端极大 quantity 不得因 int32 回绕删堆叠。
	if _, err := svc.Grant(ctx, "p1", 2001, 2147483647); err != ErrStackOverflow {
		t.Fatalf("want ErrStackOverflow got %v", err)
	}
	list, err := svc.List(ctx, "p1")
	if err != nil || len(list) != 1 || list[0].Quantity != 1 {
		t.Fatalf("stack must remain: %+v err=%v", list, err)
	}
}

func TestGrantRespectsReloadMaxStack(t *testing.T) {
	dir := writeCfgDir(t, `[
  {"id": 2001, "name": "health_potion", "max_stack": 20}
]`)
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(loadTables(t, dir))
	svc := openSvc(t, ptr.Load)
	ctx := context.Background()

	if _, err := svc.Grant(ctx, "p1", 2001, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Grant(ctx, "p1", 2001, 1); err != ErrStackOverflow {
		t.Fatalf("before reload: %v", err)
	}

	// 模拟热更：抬高 max_stack 后同一 Service 读新快照即可继续发放。
	if err := os.WriteFile(filepath.Join(dir, "tbitem.json"), []byte(`[
  {"id": 2001, "name": "health_potion", "max_stack": 50}
]`), 0o644); err != nil {
		t.Fatal(err)
	}
	ptr.Store(loadTables(t, dir))

	st, err := svc.Grant(ctx, "p1", 2001, 10)
	if err != nil || st.Quantity != 30 {
		t.Fatalf("after reload: %+v %v", st, err)
	}
}
