package bootstrap

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/modules"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func initMonolith(t *testing.T, mods *modules.Set) *Platform {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DATABASE_DSN", filepath.Join(dir, "pitaya.db"))
	t.Setenv("DATABASE_DRIVER", "sqlite")
	t.Setenv("LUBAN_DATA_DIR", filepath.Join(repoRoot(t), "data", "cfg"))
	t.Setenv("AUTH_JWT_SECRET", "dev-secret-for-tests")
	p, err := Init("monolith", false, mods)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestInitDefaultAllOnConstructsSampleServices(t *testing.T) {
	p := initMonolith(t, nil)
	if p.Accounts == nil {
		t.Fatal("account stays on")
	}
	if p.Mailbox == nil || p.Friends == nil || p.Inventory == nil || p.Shop == nil || p.RoomInvites == nil || p.Parties == nil {
		t.Fatal("default should construct every sample service")
	}
}

func TestInitShopOffLeavesInventory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pitaya.yaml")
	t.Setenv("PITAYA_MODULE_SHOP", "0")
	loaded, err := modules.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p := initMonolith(t, loaded)
	if p.Shop != nil {
		t.Fatal("shop off should not construct shop service")
	}
	if p.Inventory == nil || p.Mailbox == nil {
		t.Fatal("inventory/mailbox stay on")
	}
	if p.Accounts == nil {
		t.Fatal("account stays on")
	}
}

func TestInitDependencyMismatchFails(t *testing.T) {
	t.Setenv("PITAYA_MODULE_INVENTORY", "0")
	_, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatal("shop on with inventory off should fail before Init")
	}
}

func TestInitMailboxOnWithoutInventoryOrFriends(t *testing.T) {
	t.Setenv("PITAYA_MODULE_SHOP", "0")
	t.Setenv("PITAYA_MODULE_INVENTORY", "0")
	t.Setenv("PITAYA_MODULE_FRIENDS", "0")
	t.Setenv("PITAYA_MODULE_ROOMINVITE", "0")
	loaded, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := initMonolith(t, loaded)
	if p.Mailbox == nil {
		t.Fatal("mailbox should stay constructed")
	}
	if p.Inventory != nil || p.Friends != nil || p.Shop != nil || p.RoomInvites != nil {
		t.Fatal("disabled deps should not construct")
	}
}

func TestInitUnknownModuleFails(t *testing.T) {
	t.Setenv("PITAYA_MODULE_ARENA", "0")
	_, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatal("unknown module should fail")
	}
}

func TestInitMissingShopTableFollowsModuleSwitch(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(repoRoot(t), "data", "cfg")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "tbshop.json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_DSN", filepath.Join(t.TempDir(), "pitaya.db"))
	t.Setenv("DATABASE_DRIVER", "sqlite")
	t.Setenv("LUBAN_DATA_DIR", dir)
	t.Setenv("AUTH_JWT_SECRET", "dev-secret-for-tests")

	if p, err := Init("monolith", false, nil); err == nil {
		p.Close()
		t.Fatal("shop enabled without tbshop.json must fail")
	} else if !strings.Contains(err.Error(), "tbshop") {
		t.Fatalf("err=%v, want missing tbshop", err)
	}

	t.Setenv("PITAYA_MODULE_SHOP", "0")
	mods, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Init("monolith", false, mods)
	if err != nil {
		t.Fatalf("shop disabled without tbshop.json: %v", err)
	}
	t.Cleanup(p.Close)
	if p.Cfg.Get().TbShop.Len() != 0 {
		t.Fatal("want empty shop catalog")
	}
}
