package connector

import (
	"context"
	"errors"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/platform/env"
	"github.com/JINLINBI/pitaya-server/internal/store"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type failGate struct{}

func (failGate) EnsureBindable(context.Context, string) error {
	return errors.New("db down")
}

func bindFixture(t *testing.T) (*Connector, *auth.JWT, *domain.Service, *store.Store) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	jwt := auth.NewJWT("test-secret-16ch", 0)
	svc := domain.NewService(st.Accounts, jwt, func() *gencfg.Tables { return nil })
	h := New(nil, Deps{
		JWT:      jwt,
		Settings: env.Settings{},
		Accounts: LocalAccounts{Accounts: svc},
	})
	return h, jwt, svc, st
}

func unboundFrontend() (context.Context, session.Session) {
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, true)
	ctx := context.WithValue(context.Background(), constants.SessionCtxKey, s)
	return ctx, s
}

func TestBindEnabledAccount(t *testing.T) {
	h, _, svc, _ := bindFixture(t)
	ctx := context.Background()
	if _, err := svc.Register(ctx, "alice", "secret1"); err != nil {
		t.Fatal(err)
	}
	login, err := svc.Login(ctx, "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}

	reqCtx, sess := unboundFrontend()
	resp, err := h.Bind(reqCtx, &BindReq{Token: login.Token})
	if err != nil || resp.Code != 200 || resp.UID != login.PlayerID {
		t.Fatalf("enabled bind: %+v err=%v", resp, err)
	}
	if sess.UID() != login.PlayerID {
		t.Fatalf("session uid=%q want %q", sess.UID(), login.PlayerID)
	}
}

func TestBindDisabledAccountRejected(t *testing.T) {
	h, _, svc, st := bindFixture(t)
	ctx := context.Background()
	if _, err := svc.Register(ctx, "alice", "secret1"); err != nil {
		t.Fatal(err)
	}
	login, err := svc.Login(ctx, "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", login.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}

	reqCtx, sess := unboundFrontend()
	resp, err := h.Bind(reqCtx, &BindReq{Token: login.Token})
	if err != nil || resp.Code != 403 || resp.Msg != "account disabled" {
		t.Fatalf("disabled bind: %+v err=%v", resp, err)
	}
	if sess.UID() != "" {
		t.Fatalf("disabled bind must leave session unbound, uid=%q", sess.UID())
	}
}

func TestBindMissingAccountRejected(t *testing.T) {
	h, jwt, _, _ := bindFixture(t)
	token, _, err := jwt.Issue("999999", "ghost")
	if err != nil {
		t.Fatal(err)
	}

	reqCtx, sess := unboundFrontend()
	resp, err := h.Bind(reqCtx, &BindReq{Token: token})
	if err != nil || resp.Code != 401 || resp.Msg != "account not found" {
		t.Fatalf("missing bind: %+v err=%v", resp, err)
	}
	if sess.UID() != "" {
		t.Fatalf("missing bind must leave session unbound, uid=%q", sess.UID())
	}
}

func TestBindBadTokenRejected(t *testing.T) {
	h, _, _, _ := bindFixture(t)
	reqCtx, sess := unboundFrontend()
	resp, err := h.Bind(reqCtx, &BindReq{Token: "not-a-token"})
	if err != nil || resp.Code != 401 || resp.Msg != "invalid token" {
		t.Fatalf("bad token: %+v err=%v", resp, err)
	}
	if sess.UID() != "" {
		t.Fatalf("bad token must leave session unbound, uid=%q", sess.UID())
	}

	resp, err = h.Bind(reqCtx, &BindReq{Token: ""})
	if err != nil || resp.Code != 401 || resp.Msg != "invalid token" {
		t.Fatalf("empty token: %+v err=%v", resp, err)
	}
}

func TestBindLookupFailureRejected(t *testing.T) {
	jwt := auth.NewJWT("test-secret-16ch", 0)
	token, _, err := jwt.Issue("1", "alice")
	if err != nil {
		t.Fatal(err)
	}
	h := New(nil, Deps{JWT: jwt, Accounts: failGate{}})
	reqCtx, sess := unboundFrontend()
	resp, err := h.Bind(reqCtx, &BindReq{Token: token})
	if err != nil || resp.Code != 503 || resp.Msg != "account lookup failed" {
		t.Fatalf("lookup fail: %+v err=%v", resp, err)
	}
	if sess.UID() != "" {
		t.Fatalf("lookup failure must leave session unbound, uid=%q", sess.UID())
	}
}

func TestBindWithoutAccountGateRejected(t *testing.T) {
	jwt := auth.NewJWT("test-secret-16ch", 0)
	token, _, err := jwt.Issue("1", "alice")
	if err != nil {
		t.Fatal(err)
	}
	h := New(nil, Deps{JWT: jwt})
	reqCtx, sess := unboundFrontend()
	resp, err := h.Bind(reqCtx, &BindReq{Token: token})
	if err != nil || resp.Code != 503 {
		t.Fatalf("nil gate: %+v err=%v", resp, err)
	}
	if sess.UID() != "" {
		t.Fatalf("nil gate must leave session unbound, uid=%q", sess.UID())
	}
}
