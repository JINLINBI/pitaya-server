package roominvite

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type inviteConnector struct {
	uid   string
	front map[string]interface{}
	calls int
	fail  int
}

func (c *inviteConnector) request() context.Context {
	sessionx.SetAccountGateIfNil(sessionx.AllowAllGate{})
	s := &inviteClusterSession{inviteStubSession: &inviteStubSession{uid: c.uid, data: maps.Clone(c.front)}, conn: c}
	return context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(s))
}

type inviteClusterSession struct {
	*inviteStubSession
	conn *inviteConnector
}

func (s *inviteClusterSession) PushToFront(context.Context) error {
	s.conn.calls++
	if s.conn.calls == s.conn.fail {
		return errors.New("push session failed")
	}
	s.conn.front = maps.Clone(s.data)
	return nil
}

type keepInviteDirectory struct{ *room.MemoryLocator }

func (keepInviteDirectory) Delete(context.Context, string) error {
	return errors.New("directory delete failed")
}

func TestStaleConnectorBindCannotInvite(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		for _, who := range []string{"owner", "member"} {
			t.Run(mode+" "+who, func(t *testing.T) {
				app := newInviteFakeApp("room-10")
				loc := room.NewMemoryLocator()
				rooms := room.New(app, "connector", nil)
				rooms.SetLocator(keepInviteDirectory{loc})
				h, fr := setupLocalInvite(t, rooms)
				if mode == "cluster" {
					h, fr = setupClusterInvite(t, app, loc)
				}
				user := &inviteConnector{uid: "bob", front: map[string]interface{}{}}
				befriendHandler(t, fr, "bob", "carol")

				var roomID string
				if who == "member" {
					ownerCtx, _ := inviteBoundStub("alice")
					created, err := rooms.Create(ownerCtx, &room.CreateReq{})
					if err != nil || created.Code != 200 {
						t.Fatalf("create: %+v err=%v", created, err)
					}
					roomID = created.RoomID
				}
				app.membersErr = errors.New("members failed")
				app.membersFailIfPresent = "bob"
				app.removeMemberErr = errors.New("remove failed")
				user.fail = 2
				var err error
				if who == "owner" {
					_, err = rooms.Create(user.request(), &room.CreateReq{})
				} else {
					_, err = rooms.Enter(user.request(), &room.EnterReq{RoomID: roomID})
				}
				if err == nil {
					t.Fatal("setup should fail")
				}
				app.membersErr, app.membersFailIfPresent, app.removeMemberErr = nil, "", nil
				user.fail = 0
				roomID, _ = user.front[room.SessionInstRoomID].(string)
				if roomID == "" {
					t.Fatal("setup should leave a stale connector bind")
				}

				inv, err := h.Invite(user.request(), &InviteReq{RoomID: roomID, UID: "carol"})
				if err != nil || inv.Code != 403 {
					t.Fatalf("stale connector bind must not invite: %+v err=%v", inv, err)
				}
				if ent, err := rooms.Enter(user.request(), &room.EnterReq{RoomID: roomID}); err != nil || ent.Code != 200 {
					t.Fatalf("re-enter: %+v err=%v", ent, err)
				}
				inv, err = h.Invite(user.request(), &InviteReq{RoomID: roomID, UID: "carol"})
				if err != nil || inv.Code != 200 {
					t.Fatalf("re-entered member should invite: %+v err=%v", inv, err)
				}
			})
		}
	}
}

type ownerBindCheck struct {
	revoked bool
	err     error
}

func (o *ownerBindCheck) OwnerBindRevoked(context.Context, string, string, string) (bool, error) {
	return o.revoked, o.err
}

func TestClusterInviteConsultsOwnerBindCheck(t *testing.T) {
	app := newInviteFakeApp("room-10")
	loc := room.NewMemoryLocator()
	rooms := room.New(app, "connector", nil)
	rooms.SetLocator(loc)
	alice := &inviteConnector{uid: "alice", front: map[string]interface{}{}}
	created, err := rooms.Create(alice.request(), &room.CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	h, fr := setupClusterInvite(t, app, loc)
	check := &ownerBindCheck{revoked: true}
	h.rooms = WithOwnerBindCheck(h.rooms, check)
	befriendHandler(t, fr, "alice", "carol")
	req := &InviteReq{RoomID: created.RoomID, UID: "carol"}

	if inv, err := h.Invite(alice.request(), req); err != nil || inv.Code != 403 {
		t.Fatalf("owner-revoked bind must not invite: %+v err=%v", inv, err)
	}
	check.revoked, check.err = false, errors.New("rpc down")
	if inv, err := h.Invite(alice.request(), req); !errors.Is(err, check.err) {
		t.Fatalf("failed owner check must fail invite: %+v err=%v", inv, err)
	}
	check.err = nil
	if inv, err := h.Invite(alice.request(), req); err != nil || inv.Code != 200 {
		t.Fatalf("allowed bind should invite: %+v err=%v", inv, err)
	}
}
