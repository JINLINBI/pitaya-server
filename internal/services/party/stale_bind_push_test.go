package party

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

type partyConnector struct {
	uid   string
	front map[string]interface{}
	calls int
	fail  int
}

func (c *partyConnector) request() context.Context {
	sessionx.SetAccountGateIfNil(sessionx.AllowAllGate{})
	s := &partyClusterSession{partyStubSession: &partyStubSession{uid: c.uid, data: maps.Clone(c.front)}, conn: c}
	return context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(s))
}

type partyClusterSession struct {
	*partyStubSession
	conn *partyConnector
}

func (s *partyClusterSession) PushToFront(context.Context) error {
	s.conn.calls++
	if s.conn.calls == s.conn.fail {
		return errors.New("push session failed")
	}
	s.conn.front = maps.Clone(s.data)
	return nil
}

type keepPartyDirectory struct{ *room.MemoryLocator }

func (keepPartyDirectory) Delete(context.Context, string) error {
	return errors.New("directory delete failed")
}

func TestStaleConnectorBindCannotPartyEnter(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		t.Run(mode, func(t *testing.T) {
			app := newPartyFakeApp("room-10")
			loc := room.NewMemoryLocator()
			rooms := room.New(app, "connector", nil)
			rooms.SetLocator(keepPartyDirectory{loc})
			h := setupLocalParty(t, rooms)
			if mode == "cluster" {
				h = setupClusterParty(t, app, loc)
			}
			alice := &partyConnector{uid: "alice", front: map[string]interface{}{}, fail: 2}
			app.membersErr = errors.New("members failed")
			app.removeMemberErr = errors.New("remove failed")
			if _, err := rooms.Create(alice.request(), &room.CreateReq{}); err == nil {
				t.Fatal("setup should fail")
			}
			app.membersErr, app.removeMemberErr = nil, nil
			alice.fail = 0
			roomID, _ := alice.front[room.SessionInstRoomID].(string)
			if roomID == "" {
				t.Fatal("setup should leave a stale connector bind")
			}
			if pty, err := h.Create(alice.request()); err != nil || pty.Code != 200 {
				t.Fatalf("create party: %+v err=%v", pty, err)
			}
			ent, err := h.Enter(alice.request(), &EnterReq{RoomID: roomID})
			if err != nil || ent.Code != 403 {
				t.Fatalf("stale connector bind must not party.enter: %+v err=%v", ent, err)
			}
			if re, err := rooms.Enter(alice.request(), &room.EnterReq{RoomID: roomID}); err != nil || re.Code != 200 {
				t.Fatalf("re-enter: %+v err=%v", re, err)
			}
			ent, err = h.Enter(alice.request(), &EnterReq{RoomID: roomID})
			if err != nil || ent.Code != 200 {
				t.Fatalf("re-entered owner should party.enter: %+v err=%v", ent, err)
			}
		})
	}
}

type ownerBindCheck struct {
	revoked bool
	err     error
}

func (o *ownerBindCheck) OwnerBindRevoked(context.Context, string, string, string) (bool, error) {
	return o.revoked, o.err
}

func TestClusterPartyEnterConsultsOwnerBindCheck(t *testing.T) {
	app := newPartyFakeApp("room-10")
	loc := room.NewMemoryLocator()
	rooms := room.New(app, "connector", nil)
	rooms.SetLocator(loc)
	alice := &partyConnector{uid: "alice", front: map[string]interface{}{}}
	created, err := rooms.Create(alice.request(), &room.CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	h := setupClusterParty(t, app, loc)
	check := &ownerBindCheck{revoked: true}
	h.rooms = WithOwnerBindCheck(h.rooms, check)
	if pty, err := h.Create(alice.request()); err != nil || pty.Code != 200 {
		t.Fatalf("create party: %+v err=%v", pty, err)
	}
	req := &EnterReq{RoomID: created.RoomID}

	if ent, err := h.Enter(alice.request(), req); err != nil || ent.Code != 403 {
		t.Fatalf("owner-revoked bind must not party.enter: %+v err=%v", ent, err)
	}
	check.revoked, check.err = false, errors.New("rpc down")
	if ent, err := h.Enter(alice.request(), req); !errors.Is(err, check.err) {
		t.Fatalf("failed owner check must fail party.enter: %+v err=%v", ent, err)
	}
	check.err = nil
	if ent, err := h.Enter(alice.request(), req); err != nil || ent.Code != 200 {
		t.Fatalf("allowed bind should party.enter: %+v err=%v", ent, err)
	}
}
