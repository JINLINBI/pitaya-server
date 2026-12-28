package party

import (
	"context"
	"sync"
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/party"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/store"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

const (
	aliceID = "1"
	bobID   = "2"
	carolID = "3"
	daveID  = "4"
	erinID  = "5"
	frankID = "6"
	otherID = "7"
)

func boundInRoom(uid, roomID string) context.Context {
	ctx := handlertest.Bound(uid)
	s, _ := ctx.Value(constants.SessionCtxKey).(session.Session)
	if s != nil {
		_ = s.Set(room.SessionInstRoomID, roomID)
	}
	return ctx
}

type fakeGate struct {
	mu    sync.Mutex
	rooms map[string]fakeRoom
}

type fakeRoom struct {
	serverID string
	owner    string
}

func newFakeGate() *fakeGate {
	return &fakeGate{rooms: make(map[string]fakeRoom)}
}

func (g *fakeGate) put(roomID, serverID, owner string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rooms[roomID] = fakeRoom{serverID: serverID, owner: owner}
}

func (g *fakeGate) drop(roomID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.rooms, roomID)
}

func (g *fakeGate) Lookup(_ context.Context, roomID string) (string, string, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.rooms[roomID]
	if !ok {
		return "", "", false, nil
	}
	return r.serverID, r.owner, true, nil
}

// IsMember 默认把房主视为仍在组内的成员。
func (g *fakeGate) IsMember(_ context.Context, roomID, uid string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.rooms[roomID]
	return ok && r.owner == uid, nil
}

type fakePush struct {
	mu     sync.Mutex
	uids   []string
	route  string
	routes []string
}

func (p *fakePush) SendPushToUsers(route string, _ interface{}, uids []string, _ string) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.route = route
	p.routes = append(p.routes, route)
	p.uids = append([]string(nil), uids...)
	return nil, nil
}

func setupParty(t *testing.T) (*Handler, *fakeGate, *fakePush) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, aliceID, bobID, carolID, daveID, erinID, frankID, otherID)
	gate := newFakeGate()
	push := &fakePush{}
	h := New(Deps{
		Party:        domain.NewService(st.Parties, nil),
		Rooms:        gate,
		Push:         push,
		FrontendType: "connector",
	})
	return h, gate, push
}

func TestPartyHandlerRequiresBind(t *testing.T) {
	h, _, _ := setupParty(t)
	unbound := handlertest.Unbound()
	if resp, err := h.Create(unbound); err != nil || resp.Code != 401 {
		t.Fatalf("unbound create: %+v err=%v", resp, err)
	}
	if resp, err := h.Invite(unbound, &InviteReq{UID: bobID}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound invite: %+v err=%v", resp, err)
	}
	if resp, err := h.Accept(unbound, &AcceptReq{PartyID: "p1"}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound accept: %+v err=%v", resp, err)
	}
	if resp, err := h.Get(unbound); err != nil || resp.Code != 401 {
		t.Fatalf("unbound get: %+v err=%v", resp, err)
	}
	if resp, err := h.Leave(unbound); err != nil || resp.Code != 401 {
		t.Fatalf("unbound leave: %+v err=%v", resp, err)
	}
	if resp, err := h.Enter(unbound, &EnterReq{RoomID: "room-1"}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound enter: %+v err=%v", resp, err)
	}
}

func TestCreateInviteAcceptEnter(t *testing.T) {
	h, gate, push := setupParty(t)
	unauth, err := h.Create(handlertest.Unbound())
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound: %+v err=%v", unauth, err)
	}

	alice := handlertest.Bound(aliceID)
	created, err := h.Create(alice)
	if err != nil || created.Code != 200 || created.LeaderID != aliceID || created.PartyID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	inv, err := h.Invite(alice, &InviteReq{UID: bobID})
	if err != nil || inv.Code != 200 || inv.PartyID != created.PartyID {
		t.Fatalf("invite: %+v err=%v", inv, err)
	}
	if push.route != "onPartyInvite" || len(push.uids) != 1 || push.uids[0] != bobID {
		t.Fatalf("invite push: %+v", push)
	}

	bob := handlertest.Bound(bobID)
	acc, err := h.Accept(bob, &AcceptReq{PartyID: created.PartyID})
	if err != nil || acc.Code != 200 || len(acc.Members) != 2 {
		t.Fatalf("accept: %+v err=%v", acc, err)
	}

	got, err := h.Get(bob)
	if err != nil || got.Code != 200 || got.PartyID != created.PartyID {
		t.Fatalf("get: %+v err=%v", got, err)
	}

	gate.put("room-1", "room-10", aliceID)
	ent, err := h.Enter(boundInRoom(aliceID, "room-1"), &EnterReq{RoomID: "room-1"})
	if err != nil || ent.Code != 200 || ent.RoomID != "room-1" || ent.ServerID != "room-10" {
		t.Fatalf("enter: %+v err=%v", ent, err)
	}
	if push.route != "onPartyRoom" || len(push.uids) != 1 || push.uids[0] != bobID {
		t.Fatalf("room push: %+v", push)
	}

	bobRoom, err := h.Get(bob)
	if err != nil || bobRoom.RoomID != "room-1" || bobRoom.ServerID != "room-10" {
		t.Fatalf("member room: %+v err=%v", bobRoom, err)
	}

	leave, err := h.Leave(bob)
	if err != nil || leave.Code != 200 || leave.Disbanded {
		t.Fatalf("member leave: %+v err=%v", leave, err)
	}
	disband, err := h.Leave(alice)
	if err != nil || disband.Code != 200 || !disband.Disbanded {
		t.Fatalf("leader leave: %+v err=%v", disband, err)
	}
}

func TestPartyRejects(t *testing.T) {
	h, gate, _ := setupParty(t)
	alice := handlertest.Bound(aliceID)
	created, err := h.Create(alice)
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	dup, err := h.Create(alice)
	if err != nil || dup.Code != 409 {
		t.Fatalf("dup create: %+v err=%v", dup, err)
	}

	if inv, err := h.Invite(alice, &InviteReq{UID: bobID}); err != nil || inv.Code != 200 {
		t.Fatalf("invite bob: %+v err=%v", inv, err)
	}
	if acc, err := h.Accept(handlertest.Bound(bobID), &AcceptReq{PartyID: created.PartyID}); err != nil || acc.Code != 200 {
		t.Fatalf("bob accept: %+v err=%v", acc, err)
	}
	if dupBob, err := h.Create(handlertest.Bound(bobID)); err != nil || dupBob.Code != 409 {
		t.Fatalf("bob already in party: %+v err=%v", dupBob, err)
	}

	other, err := h.Create(handlertest.Bound(frankID))
	if err != nil || other.Code != 200 {
		t.Fatalf("frank create: %+v err=%v", other, err)
	}
	busy, err := h.Invite(alice, &InviteReq{UID: frankID})
	if err != nil || busy.Code != 409 || busy.Msg != "already in a party" {
		t.Fatalf("invite busy: %+v err=%v", busy, err)
	}

	if inv, err := h.Invite(alice, &InviteReq{UID: carolID}); err != nil || inv.Code != 200 {
		t.Fatalf("invite carol: %+v err=%v", inv, err)
	}
	noInv, err := h.Accept(handlertest.Bound(daveID), &AcceptReq{PartyID: created.PartyID})
	if err != nil || noInv.Code != 403 || noInv.Msg != "no invite" {
		t.Fatalf("no invite: %+v err=%v", noInv, err)
	}

	memberLead, err := h.Invite(handlertest.Bound(bobID), &InviteReq{UID: erinID})
	if err != nil || memberLead.Code != 403 || memberLead.Msg != "not party leader" {
		t.Fatalf("bob invite: %+v err=%v", memberLead, err)
	}

	gate.put("room-1", "room-10", otherID)
	notOwner, err := h.Enter(boundInRoom(aliceID, "room-1"), &EnterReq{RoomID: "room-1"})
	if err != nil || notOwner.Code != 403 || notOwner.Msg != "not room owner" {
		t.Fatalf("not owner: %+v err=%v", notOwner, err)
	}
	missing, err := h.Enter(alice, &EnterReq{RoomID: "no-such"})
	if err != nil || missing.Code != 404 {
		t.Fatalf("missing room: %+v err=%v", missing, err)
	}
}

func TestEnterGoneRoom(t *testing.T) {
	h, gate, _ := setupParty(t)
	alice := handlertest.Bound(aliceID)
	if created, err := h.Create(alice); err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	gate.put("room-1", "room-10", aliceID)
	gate.drop("room-1")
	ent, err := h.Enter(alice, &EnterReq{RoomID: "room-1"})
	if err != nil || ent.Code != 404 || ent.Msg != "room not found" {
		t.Fatalf("gone room: %+v err=%v", ent, err)
	}
}

func TestPartyHandlerRejectsDisabledAccount(t *testing.T) {
	h, _, _ := setupParty(t)
	handlertest.UseDisabledAccounts(t, aliceID)
	ctx := handlertest.Bound(aliceID)
	handlertest.DisabledCheck(t, "create")(h.Create(ctx))
	handlertest.DisabledCheck(t, "invite")(h.Invite(ctx, &InviteReq{UID: bobID}))
	handlertest.DisabledCheck(t, "accept")(h.Accept(ctx, &AcceptReq{PartyID: "p1"}))
	handlertest.DisabledCheck(t, "get")(h.Get(ctx))
	handlertest.DisabledCheck(t, "leave")(h.Leave(ctx))
	handlertest.DisabledCheck(t, "enter")(h.Enter(ctx, &EnterReq{RoomID: "room-1"}))
}
