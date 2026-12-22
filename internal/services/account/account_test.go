package account

import (
	"context"
	"testing"
	"time"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/platform/ratelimit"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func TestRegisterLoginRateLimited(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	svc := domain.NewService(st.Accounts, auth.NewJWT("test-secret-16ch", 0), func() *gencfg.Tables { return nil })
	h := New(Deps{
		Accounts:      svc,
		RegisterLimit: ratelimit.New(1, time.Minute),
		LoginLimit:    ratelimit.New(1, time.Minute),
	})
	ctx := context.Background()

	resp, err := h.Register(ctx, &RegisterReq{Username: "alice", Password: "secret1"})
	if err != nil || resp.Code != 200 {
		t.Fatalf("register1: %+v err=%v", resp, err)
	}
	resp, err = h.Register(ctx, &RegisterReq{Username: "alice", Password: "secret1"})
	if err != nil || resp.Code != 429 || resp.Msg != "rate limited" {
		t.Fatalf("register limited: %+v err=%v", resp, err)
	}

	login, err := h.Login(ctx, &LoginReq{Username: "alice", Password: "secret1"})
	if err != nil || login.Code != 200 {
		t.Fatalf("login1: %+v err=%v", login, err)
	}
	login, err = h.Login(ctx, &LoginReq{Username: "alice", Password: "secret1"})
	if err != nil || login.Code != 429 || login.Msg != "rate limited" {
		t.Fatalf("login limited: %+v err=%v", login, err)
	}
}
