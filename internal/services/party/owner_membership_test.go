package party

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
)

// remoteOwnerBindCheck 直接调用 owner 侧的 room.bind.check 实现。
type remoteOwnerBindCheck struct {
	remote *room.BindRemote
}

func (c remoteOwnerBindCheck) OwnerBindRevoked(ctx context.Context, _, roomID, uid string) (bool, error) {
	resp, err := c.remote.Check(ctx, &sessionpb.ClearInstBindReq{Uid: uid, RoomId: roomID})
	if err != nil {
		return false, err
	}
	switch resp.GetCode() {
	case 200:
		return false, nil
	case 403:
		return true, nil
	default:
		return false, fmt.Errorf("bind check: %d %s", resp.GetCode(), resp.GetMsg())
	}
}

type ownerPartyFixture struct {
	app    *partyFakeApp
	loc    room.Locator
	rooms  *room.Room
	h      *Handler
	ctx    context.Context
	sess   *partyStubSession
	roomID string
}

func newOwnerPartyFixture(t *testing.T, mode string) *ownerPartyFixture {
	t.Helper()
	f := &ownerPartyFixture{app: newPartyFakeApp("room-10"), loc: room.NewMemoryLocator()}
	f.rooms = room.New(f.app, "connector", nil)
	f.rooms.SetLocator(f.loc)
	f.ctx, f.sess = partyBoundStub("alice")
	created, err := f.rooms.Create(f.ctx, &room.CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	f.roomID = created.RoomID
	bobCtx, _ := partyBoundStub("bob")
	if ent, err := f.rooms.Enter(bobCtx, &room.EnterReq{RoomID: f.roomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}
	f.attach(t, mode)
	return f
}

func (f *ownerPartyFixture) attach(t *testing.T, mode string) {
	t.Helper()
	f.h = setupLocalParty(t, f.rooms)
	if mode == "cluster" {
		f.h = setupClusterParty(t, f.app, f.loc)
		f.h.rooms = WithOwnerBindCheck(f.h.rooms, remoteOwnerBindCheck{room.NewBindRemote(f.rooms)})
	}
	if pty, err := f.h.Create(f.ctx); err != nil || pty.Code != 200 {
		t.Fatalf("create party: %+v err=%v", pty, err)
	}
}

func (f *ownerPartyFixture) enter() (*EnterResp, error) {
	return f.h.Enter(f.ctx, &EnterReq{RoomID: f.roomID})
}

func (f *ownerPartyFixture) requireUnbound(t *testing.T) {
	t.Helper()
	got, err := f.h.Get(f.ctx)
	if err != nil || got.Code != 200 || got.RoomID != "" {
		t.Fatalf("refused party.enter must not bind the party: %+v err=%v", got, err)
	}
}

func TestBoundOwnerOutsideGroupCannotPartyEnter(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		t.Run(mode, func(t *testing.T) {
			f := newOwnerPartyFixture(t, mode)
			if err := f.app.GroupRemoveMember(context.Background(), room.InstanceGroup(f.roomID), "alice"); err != nil {
				t.Fatal(err)
			}
			if f.sess.Get(room.SessionInstRoomID) != f.roomID {
				t.Fatalf("owner session should still be bound, got %v", f.sess.Get(room.SessionInstRoomID))
			}
			ent, err := f.enter()
			if err != nil || ent.Code != 403 || ent.Msg != "not in room" {
				t.Fatalf("owner outside the group must not party.enter: %+v err=%v", ent, err)
			}
			f.requireUnbound(t)

			if re, err := f.rooms.Enter(f.ctx, &room.EnterReq{RoomID: f.roomID}); err != nil || re.Code != 200 {
				t.Fatalf("re-enter: %+v err=%v", re, err)
			}
			if ent, err := f.enter(); err != nil || ent.Code != 200 {
				t.Fatalf("re-entered owner should party.enter: %+v err=%v", ent, err)
			}
		})
	}
}

func TestPartyEnterMembershipLookupFailure(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		t.Run(mode, func(t *testing.T) {
			f := newOwnerPartyFixture(t, mode)
			f.app.containsErr = errors.New("group lookup failed")
			if ent, err := f.enter(); !errors.Is(err, f.app.containsErr) {
				t.Fatalf("membership lookup error must fail party.enter: %+v err=%v", ent, err)
			}
			f.requireUnbound(t)

			f.app.containsErr = nil
			if err := f.app.GroupDelete(context.Background(), room.InstanceGroup(f.roomID)); err != nil {
				t.Fatal(err)
			}
			if ent, err := f.enter(); err != nil || ent.Code != 403 || ent.Msg != "not in room" {
				t.Fatalf("deleted group must count as not a member: %+v err=%v", ent, err)
			}
			f.requireUnbound(t)
		})
	}
}

func TestRecoveredOwnerPartyEnterRequiresMembership(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		t.Run(mode, func(t *testing.T) {
			f := newOwnerPartyFixture(t, mode)
			f.rooms = room.New(f.app, "connector", nil)
			f.rooms.SetLocator(f.loc)
			if err := f.rooms.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			f.attach(t, mode)
			if ent, err := f.enter(); err != nil || ent.Code != 200 || ent.RoomID != f.roomID {
				t.Fatalf("recovered bound member owner should party.enter: %+v err=%v", ent, err)
			}

			f.attach(t, mode)
			if err := f.app.GroupRemoveMember(context.Background(), room.InstanceGroup(f.roomID), "alice"); err != nil {
				t.Fatal(err)
			}
			if ent, err := f.enter(); err != nil || ent.Code != 403 || ent.Msg != "not in room" {
				t.Fatalf("recovered owner outside the group must not party.enter: %+v err=%v", ent, err)
			}
			f.requireUnbound(t)
		})
	}
}
