package account

import (
	"context"
	"strconv"
	"testing"
	"time"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/services/account/accountpb"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func accountFixture(t *testing.T) (*Handler, *auth.JWT, *store.Store) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	jwt := auth.NewJWT("test-secret-16ch", 0)
	svc := domain.NewService(st.Accounts, jwt, func() *gencfg.Tables { return nil })
	return New(Deps{Accounts: svc}), jwt, st
}

func TestRegisterThenLoginIssuesToken(t *testing.T) {
	h, jwt, _ := accountFixture(t)
	ctx := context.Background()

	reg, err := h.Register(ctx, &RegisterReq{Username: " alice ", Password: "secret1"})
	if err != nil || reg.Code != 200 || reg.Msg != "ok" {
		t.Fatalf("register: %+v err=%v", reg, err)
	}
	if id, err := strconv.ParseUint(reg.PlayerID, 10, 64); err != nil || id == 0 {
		t.Fatalf("player id %q must be a positive decimal", reg.PlayerID)
	}

	login, err := h.Login(ctx, &LoginReq{Username: "alice", Password: "secret1"})
	if err != nil || login.Code != 200 || login.PlayerID != reg.PlayerID {
		t.Fatalf("login: %+v err=%v", login, err)
	}
	if login.ExpireAt <= time.Now().Unix() {
		t.Fatalf("expire_at %d should be in the future", login.ExpireAt)
	}
	claims, err := jwt.VerifyClaims(login.Token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.PlayerID != reg.PlayerID || claims.Username != "alice" {
		t.Fatalf("claims: %+v", claims)
	}
}

func TestRegisterRejections(t *testing.T) {
	h, _, _ := accountFixture(t)
	ctx := context.Background()
	if resp, err := h.Register(ctx, &RegisterReq{Username: "alice", Password: "secret1"}); err != nil || resp.Code != 200 {
		t.Fatalf("register: %+v err=%v", resp, err)
	}
	for _, tc := range []struct {
		name string
		req  *RegisterReq
		code int
	}{
		{"nil request", nil, 400},
		{"short username", &RegisterReq{Username: "a", Password: "secret1"}, 400},
		{"short password", &RegisterReq{Username: "bob", Password: "123"}, 400},
		{"duplicate", &RegisterReq{Username: "alice", Password: "secret1"}, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := h.Register(ctx, tc.req)
			if err != nil || resp.Code != tc.code || resp.PlayerID != "" || resp.Msg == "" {
				t.Fatalf("got %+v err=%v want %d", resp, err, tc.code)
			}
		})
	}
}

func TestLoginRejections(t *testing.T) {
	h, _, st := accountFixture(t)
	ctx := context.Background()
	for _, name := range []string{"alice", "bob"} {
		if resp, err := h.Register(ctx, &RegisterReq{Username: name, Password: "secret1"}); err != nil || resp.Code != 200 {
			t.Fatalf("register %s: %+v err=%v", name, resp, err)
		}
	}
	if err := st.DB.Model(&domain.Entity{}).Where("username = ?", "bob").Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		req  *LoginReq
		code int
		msg  string
	}{
		{"nil request", nil, 400, "username required"},
		{"wrong password", &LoginReq{Username: "alice", Password: "wrong12"}, 401, "invalid credentials"},
		{"unknown user", &LoginReq{Username: "carol", Password: "secret1"}, 401, "invalid credentials"},
		{"disabled", &LoginReq{Username: "bob", Password: "secret1"}, 403, "account disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := h.Login(ctx, tc.req)
			if err != nil || resp.Code != tc.code || resp.Msg != tc.msg || resp.Token != "" {
				t.Fatalf("got %+v err=%v want %d %q", resp, err, tc.code, tc.msg)
			}
		})
	}
}

func TestAccountHandlerWithoutService(t *testing.T) {
	h := New(Deps{})
	ctx := context.Background()
	if resp, err := h.Register(ctx, &RegisterReq{Username: "alice", Password: "secret1"}); err == nil || resp != nil {
		t.Fatalf("register: %+v err=%v", resp, err)
	}
	if resp, err := h.Login(ctx, &LoginReq{Username: "alice", Password: "secret1"}); err == nil || resp != nil {
		t.Fatalf("login: %+v err=%v", resp, err)
	}
}

func TestRemoteCheckBindEdgeCases(t *testing.T) {
	h, _, st := accountFixture(t)
	ctx := context.Background()
	remote := NewRemote(h.accounts)
	for _, req := range []*accountpb.BindCheckReq{nil, {}, {PlayerId: "  "}, {PlayerId: "alice"}} {
		resp, err := remote.CheckBind(ctx, req)
		if err != nil || resp.Code != 401 {
			t.Fatalf("req %v: %+v err=%v", req, resp, err)
		}
	}
	if resp, err := NewRemote(nil).CheckBind(ctx, &accountpb.BindCheckReq{PlayerId: "1"}); err == nil || resp != nil {
		t.Fatalf("nil service: %+v err=%v", resp, err)
	}
	if err := st.DB.Migrator().DropTable(&domain.Entity{}); err != nil {
		t.Fatal(err)
	}
	if resp, err := remote.CheckBind(ctx, &accountpb.BindCheckReq{PlayerId: "1"}); err == nil || resp != nil {
		t.Fatalf("lookup failure must surface as rpc error: %+v err=%v", resp, err)
	}
}
