package roominvite

import (
	"context"
	"sync"
	"testing"

	friendsdomain "github.com/JINLINBI/pitaya-server/internal/domain/friends"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/roominvite"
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
	ginaID  = "7"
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
	mu      sync.Mutex
	rooms   map[string]fakeRoom
	members map[string]map[string]struct{}
}

type fakeRoom struct {
	serverID string
	owner    string
}

func newFakeGate() *fakeGate {
	return &fakeGate{
		rooms:   make(map[string]fakeRoom),
		members: make(map[string]map[string]struct{}),
	}
}

func (g *fakeGate) put(roomID, serverID, owner string, members ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rooms[roomID] = fakeRoom{serverID: serverID, owner: owner}
	set := make(map[string]struct{})
	for _, m := range members {
		set[m] = struct{}{}
	}
	g.members[roomID] = set
}

func (g *fakeGate) drop(roomID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.rooms, roomID)
	delete(g.members, roomID)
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

func (g *fakeGate) IsMember(_ context.Context, roomID, uid string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.members[roomID][uid]
	return ok, nil
}

type fakePush struct {
	mu    sync.Mutex
	uids  []string
	route string
}

func (p *fakePush) SendPushToUsers(route string, _ interface{}, uids []string, _ string) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.route = route
	p.uids = append([]string(nil), uids...)
	return nil, nil
}

func setupInvite(t *testing.T) (*Handler, *friendsdomain.Service, *fakeGate, *fakePush) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, aliceID, bobID, carolID, daveID, erinID, frankID, ginaID)
	fr := friendsdomain.NewService(st.Friends, nil)
	gate := newFakeGate()
	push := &fakePush{}
	h := New(Deps{
		Invites:      domain.NewService(st.RoomInvites, fr),
		Rooms:        gate,
		Push:         push,
		FrontendType: "connector",
	})
	return h, fr, gate, push
}

func befriendHandler(t *testing.T, fr *friendsdomain.Service, a, b string) {
	t.Helper()
	ctx := context.Background()
	if _, err := fr.Request(ctx, a, b); err != nil {
		t.Fatal(err)
	}
	if err := fr.Accept(ctx, b, a); err != nil {
		t.Fatal(err)
	}
}

func TestRoomInviteHandlerRequiresBind(t *testing.T) {
	h, _, _, _ := setupInvite(t)
	unbound := handlertest.Unbound()
	if resp, err := h.Invite(unbound, &InviteReq{RoomID: "room-1", UID: carolID}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound invite: %+v err=%v", resp, err)
	}
	if resp, err := h.List(unbound); err != nil || resp.Code != 401 {
		t.Fatalf("unbound list: %+v err=%v", resp, err)
	}
	if resp, err := h.Accept(unbound, &AcceptReq{RoomID: "room-1"}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound accept: %+v err=%v", resp, err)
	}
}

func TestInviteAcceptEnterPath(t *testing.T) {
	h, fr, gate, push := setupInvite(t)
	gate.put("room-1", "room-10", aliceID, aliceID, bobID)
	befriendHandler(t, fr, aliceID, carolID)

	unauth, err := h.Invite(handlertest.Unbound(), &InviteReq{RoomID: "room-1", UID: carolID})
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound: %+v err=%v", unauth, err)
	}

	alice := boundInRoom(aliceID, "room-1")
	inv, err := h.Invite(alice, &InviteReq{RoomID: "room-1", UID: carolID})
	if err != nil || inv.Code != 200 || inv.RoomID != "room-1" || inv.ServerID != "room-10" {
		t.Fatalf("owner invite: %+v err=%v", inv, err)
	}
	if push.route != "onRoomInvite" || len(push.uids) != 1 || push.uids[0] != carolID {
		t.Fatalf("push: %+v", push)
	}

	carol := handlertest.Bound(carolID)
	list, err := h.List(carol)
	if err != nil || list.Code != 200 || len(list.Invites) != 1 || list.Invites[0].RoomID != "room-1" {
		t.Fatalf("list: %+v err=%v", list, err)
	}

	acc, err := h.Accept(carol, &AcceptReq{RoomID: "room-1"})
	if err != nil || acc.Code != 200 || acc.RoomID != "room-1" || acc.ServerID != "room-10" {
		t.Fatalf("accept: %+v err=%v", acc, err)
	}

	// 成员也可邀请。
	befriendHandler(t, fr, bobID, daveID)
	bobInv, err := h.Invite(boundInRoom(bobID, "room-1"), &InviteReq{RoomID: "room-1", UID: daveID})
	if err != nil || bobInv.Code != 200 {
		t.Fatalf("member invite: %+v err=%v", bobInv, err)
	}
}

func TestInviteRejects(t *testing.T) {
	h, fr, gate, _ := setupInvite(t)
	gate.put("room-1", "room-10", aliceID, aliceID)
	alice := boundInRoom(aliceID, "room-1")

	stranger, err := h.Invite(alice, &InviteReq{RoomID: "room-1", UID: erinID})
	if err != nil || stranger.Code != 403 || stranger.Msg != "not friends" {
		t.Fatalf("stranger: %+v err=%v", stranger, err)
	}

	if _, err := fr.Request(context.Background(), aliceID, frankID); err != nil {
		t.Fatal(err)
	}
	pending, err := h.Invite(alice, &InviteReq{RoomID: "room-1", UID: frankID})
	if err != nil || pending.Code != 403 || pending.Msg != "not friends" {
		t.Fatalf("pending: %+v err=%v", pending, err)
	}

	befriendHandler(t, fr, ginaID, aliceID)
	nonMember, err := h.Invite(handlertest.Bound(ginaID), &InviteReq{RoomID: "room-1", UID: aliceID})
	if err != nil || nonMember.Code != 403 || nonMember.Msg != "not room member" {
		t.Fatalf("non-member: %+v err=%v", nonMember, err)
	}

	missing, err := h.Invite(alice, &InviteReq{RoomID: "no-such", UID: frankID})
	if err != nil || missing.Code != 404 {
		t.Fatalf("missing room: %+v err=%v", missing, err)
	}

	noInv, err := h.Accept(handlertest.Bound(erinID), &AcceptReq{RoomID: "room-1"})
	if err != nil || noInv.Code != 403 || noInv.Msg != "no invite" {
		t.Fatalf("accept without invite: %+v err=%v", noInv, err)
	}
}

func TestAcceptRejectsGoneRoom(t *testing.T) {
	h, fr, gate, _ := setupInvite(t)
	gate.put("room-1", "room-10", aliceID, aliceID)
	befriendHandler(t, fr, aliceID, carolID)
	if inv, err := h.Invite(boundInRoom(aliceID, "room-1"), &InviteReq{RoomID: "room-1", UID: carolID}); err != nil || inv.Code != 200 {
		t.Fatalf("invite: %+v err=%v", inv, err)
	}
	gate.drop("room-1")
	acc, err := h.Accept(handlertest.Bound(carolID), &AcceptReq{RoomID: "room-1"})
	if err != nil || acc.Code != 404 || acc.Msg != "room not found" {
		t.Fatalf("gone room: %+v err=%v", acc, err)
	}
}

func TestRoomInviteHandlerRejectsDisabledAccount(t *testing.T) {
	h, _, _, _ := setupInvite(t)
	handlertest.UseDisabledAccounts(t, aliceID)
	ctx := handlertest.Bound(aliceID)
	handlertest.DisabledCheck(t, "invite")(h.Invite(ctx, &InviteReq{RoomID: "room-1", UID: bobID}))
	handlertest.DisabledCheck(t, "list")(h.List(ctx))
	handlertest.DisabledCheck(t, "accept")(h.Accept(ctx, &AcceptReq{RoomID: "room-1"}))
}
