package account

import (
	"context"
	"errors"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"gorm.io/gorm"
)

func testAccountService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Entity{}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(NewRepository(gdb), auth.NewJWT("test-secret-16ch", 0), func() *gencfg.Tables { return nil })
	return svc, gdb
}

func TestEnsureBindableEnabledDisabledMissing(t *testing.T) {
	svc, gdb := testAccountService(t)
	ctx := context.Background()

	reg, err := svc.Register(ctx, "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureBindable(ctx, reg.PlayerID); err != nil {
		t.Fatalf("enabled: %v", err)
	}

	if err := gdb.Model(&Entity{}).Where("id = ?", reg.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureBindable(ctx, reg.PlayerID); !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("disabled: %v", err)
	}

	if err := svc.EnsureBindable(ctx, "999999"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := svc.EnsureBindable(ctx, "not-an-id"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("bad id: %v", err)
	}
}

func TestLoginRejectsDisabledAccount(t *testing.T) {
	svc, gdb := testAccountService(t)
	ctx := context.Background()
	if _, err := svc.Register(ctx, "bobxx", "secret1"); err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&Entity{}).Where("username = ?", "bobxx").Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, "bobxx", "secret1"); !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("login disabled: %v", err)
	}
}
