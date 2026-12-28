package cfgmgr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/cfgtest"
)

func TestManagerRejectsMissingShop(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeGlobal(t, dir, goodCfg)
	writeItems(t, dir, goodItems)
	cfgtest.FillDir(t, dir)
	if _, err := NewManager(dir); err == nil || !strings.Contains(err.Error(), "tbshop") {
		t.Fatalf("startup without tbshop.json: err=%v", err)
	}

	writeShop(t, dir, goodShop)
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	prev := m.Hash()

	legacy := cfgtest.FillFiles(t, map[string][]byte{
		"tbglobalconfig.json": []byte(tighterCfg),
		"tbitem.json":         []byte(goodItems),
	})
	snap := snapshotFromFiles("peer", legacy)
	if err := m.ApplyRemote(snap); err == nil {
		t.Fatal("remote snapshot without tbshop.json must be rejected")
	}
	store := &MemoryStore{}
	if err := store.Put(ctx, snap); err != nil {
		t.Fatal(err)
	}
	m.SetStore(store)
	if err := m.CatchUp(ctx); err == nil {
		t.Fatal("stored snapshot without tbshop.json must be rejected")
	}
	assertFileExists(t, dir, "tbshop.json")

	if err := os.Remove(filepath.Join(dir, "tbshop.json")); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(ctx); err == nil {
		t.Fatal("reload without tbshop.json must be rejected")
	}
	m.SetStore(&MemoryStore{})
	if err := m.SeedIfEmpty(ctx); err == nil {
		t.Fatal("seed without tbshop.json must be rejected")
	}
	if m.Hash() != prev || m.Get().TbShop.Len() == 0 {
		t.Fatal("rejected loads must keep the previous shop catalog")
	}
}

func TestManagerAllowsMissingShopWhenDisabled(t *testing.T) {
	dir := t.TempDir()
	writeGlobal(t, dir, goodCfg)
	writeItems(t, dir, goodItems)
	cfgtest.FillDir(t, dir)
	m, err := NewManager(dir, shopDisabled)
	if err != nil {
		t.Fatal(err)
	}
	if m.Get().TbShop == nil || m.Get().TbShop.Len() != 0 {
		t.Fatal("want empty shop catalog")
	}
	m.SetStore(&MemoryStore{})
	if err := m.SeedIfEmpty(context.Background()); err != nil {
		t.Fatal(err)
	}
}
