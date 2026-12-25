package account

import (
	"context"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/services/account/accountpb"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func TestRemoteCheckBindEnabledDisabledMissing(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	svc := domain.NewService(st.Accounts, auth.NewJWT("test-secret-16ch", 0), func() *gencfg.Tables { return nil })
	remote := NewRemote(svc)
	ctx := context.Background()

	reg, err := svc.Register(ctx, "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := remote.CheckBind(ctx, &accountpb.BindCheckReq{PlayerId: reg.PlayerID})
	if err != nil || ok.Code != 200 {
		t.Fatalf("enabled: %+v err=%v", ok, err)
	}

	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", reg.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	disabled, err := remote.CheckBind(ctx, &accountpb.BindCheckReq{PlayerId: reg.PlayerID})
	if err != nil || disabled.Code != 403 {
		t.Fatalf("disabled: %+v err=%v", disabled, err)
	}

	missing, err := remote.CheckBind(ctx, &accountpb.BindCheckReq{PlayerId: "999999"})
	if err != nil || missing.Code != 401 {
		t.Fatalf("missing: %+v err=%v", missing, err)
	}
}
