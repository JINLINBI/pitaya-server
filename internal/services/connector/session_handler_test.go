package connector

import (
	"context"
	"errors"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/platform/env"
	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	perrors "github.com/topfreegames/pitaya/v3/pkg/errors"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func wantPitayaErr(t *testing.T, err error, code, failed string) {
	t.Helper()
	var pe *perrors.Error
	if !errors.As(err, &pe) || pe.Code != code || pe.Metadata["failed"] != failed {
		t.Fatalf("err=%v want %s failed=%s", err, code, failed)
	}
}

func TestDemoLoginRejections(t *testing.T) {
	h := New(nil, Deps{Settings: env.Settings{AllowDemoLogin: true}})

	ctx, s := unboundFrontend()
	resp, err := h.Login(ctx, &LoginReq{Username: "   "})
	if err != nil || resp.Code != 400 || s.UID() != "" {
		t.Fatalf("blank username: %+v err=%v uid=%q", resp, err, s.UID())
	}

	_, err = h.Login(context.Background(), &LoginReq{Username: "alice"})
	wantPitayaErr(t, err, "CN-LOGIN", "session")

	resp, err = h.Login(ctx, &LoginReq{Username: " alice "})
	if err != nil || resp.Code != 200 || s.UID() != "demo:alice" {
		t.Fatalf("trimmed login: %+v err=%v uid=%q", resp, err, s.UID())
	}
	_, err = h.Login(ctx, &LoginReq{Username: "bob"})
	wantPitayaErr(t, err, "CN-LOGIN", "bind")
	if s.UID() != "demo:alice" || s.Get("username") != "alice" {
		t.Fatalf("second login changed session: uid=%q username=%v", s.UID(), s.Get("username"))
	}
}

func TestBindStoresClaimsAndRejectsRebind(t *testing.T) {
	h, _, svc, _ := bindFixture(t)
	ctx := context.Background()
	tokens := map[string]string{}
	ids := map[string]string{}
	for _, name := range []string{"alice", "bob"} {
		if _, err := svc.Register(ctx, name, "secret1"); err != nil {
			t.Fatal(err)
		}
		login, err := svc.Login(ctx, name, "secret1")
		if err != nil {
			t.Fatal(err)
		}
		tokens[name], ids[name] = login.Token, login.PlayerID
	}

	_, err := h.Bind(ctx, &BindReq{Token: tokens["alice"]})
	wantPitayaErr(t, err, "CN-BIND", "session")

	reqCtx, s := unboundFrontend()
	resp, err := h.Bind(reqCtx, &BindReq{Token: " " + tokens["alice"] + " "})
	if err != nil || resp.Code != 200 {
		t.Fatalf("bind: %+v err=%v", resp, err)
	}
	if s.Get("player_id") != ids["alice"] || s.Get("username") != "alice" {
		t.Fatalf("session data player_id=%v username=%v", s.Get("player_id"), s.Get("username"))
	}

	_, err = h.Bind(reqCtx, &BindReq{Token: tokens["bob"]})
	wantPitayaErr(t, err, "CN-BIND", "bind")
	if s.UID() != ids["alice"] || s.Get("player_id") != ids["alice"] || s.Get("username") != "alice" {
		t.Fatalf("rebind changed session: uid=%q data=%v", s.UID(), s.GetData())
	}
}

func TestBindRejectsUnverifiableRequests(t *testing.T) {
	h, _, _, _ := bindFixture(t)
	foreign, _, err := auth.NewJWT("another-secret-16", 0).Issue("1", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		h    *Connector
		req  *BindReq
	}{
		{"nil request", h, nil},
		{"foreign secret", h, &BindReq{Token: foreign}},
		{"no jwt", New(nil, Deps{}), &BindReq{Token: foreign}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, s := unboundFrontend()
			resp, err := tc.h.Bind(ctx, tc.req)
			if err != nil || resp.Code != 401 || resp.Msg != "invalid token" || s.UID() != "" {
				t.Fatalf("got %+v err=%v uid=%q", resp, err, s.UID())
			}
		})
	}
}

type sessionApp struct {
	pitaya.Pitaya
	s session.Session
}

func (a sessionApp) GetSessionFromCtx(context.Context) session.Session { return a.s }

func TestConnectorUsesAppSession(t *testing.T) {
	_, s := unboundFrontend()
	h := New(sessionApp{s: s}, Deps{Settings: env.Settings{AllowDemoLogin: true}})
	resp, err := h.Login(context.Background(), &LoginReq{Username: "alice"})
	if err != nil || resp.Code != 200 || s.UID() != "demo:alice" {
		t.Fatalf("login via app session: %+v err=%v uid=%q", resp, err, s.UID())
	}
}

func TestClearInstBindRejections(t *testing.T) {
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, true)
	ctx := context.Background()
	if err := s.Bind(ctx, "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(room.SessionInstRoomID, "room-1"); err != nil {
		t.Fatal(err)
	}
	remote := NewSessionRemote(pool)
	for _, req := range []*sessionpb.ClearInstBindReq{nil, {Uid: "1"}, {RoomId: "room-1"}, {Uid: " ", RoomId: " "}} {
		resp, err := remote.ClearInstBind(ctx, req)
		if err != nil || resp.Code != 400 {
			t.Fatalf("req %v: %+v err=%v", req, resp, err)
		}
	}
	if got := s.Get(room.SessionInstRoomID); got != "room-1" {
		t.Fatalf("rejected request changed bind: %v", got)
	}
	resp, err := NewSessionRemote(nil).ClearInstBind(ctx, &sessionpb.ClearInstBindReq{Uid: "1", RoomId: "room-1"})
	if err != nil || resp.Code != 503 {
		t.Fatalf("nil pool: %+v err=%v", resp, err)
	}
	resp, err = remote.ClearInstBind(ctx, &sessionpb.ClearInstBindReq{Uid: " 1 ", RoomId: " room-1 "})
	if err != nil || resp.Code != 200 || s.Get(room.SessionInstRoomID) != "" {
		t.Fatalf("trimmed clear: %+v err=%v bind=%v", resp, err, s.Get(room.SessionInstRoomID))
	}
}
