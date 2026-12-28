package roominvite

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

type ownerInviteFixture struct {
	app    *inviteFakeApp
	loc    room.Locator
	rooms  *room.Room
	h      *Handler
	ctx    context.Context
	sess   *inviteStubSession
	roomID string
}

func newOwnerInviteFixture(t *testing.T, mode string) *ownerInviteFixture {
	t.Helper()
	f := &ownerInviteFixture{app: newInviteFakeApp("room-10"), loc: room.NewMemoryLocator()}
	f.rooms = room.New(f.app, "connector", nil)
	f.rooms.SetLocator(f.loc)
	f.ctx, f.sess = inviteBoundStub("alice")
	created, err := f.rooms.Create(f.ctx, &room.CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	f.roomID = created.RoomID
	bobCtx, _ := inviteBoundStub("bob")
	if ent, err := f.rooms.Enter(bobCtx, &room.EnterReq{RoomID: f.roomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}
	f.attach(t, mode)
	return f
}

func (f *ownerInviteFixture) attach(t *testing.T, mode string) {
	t.Helper()
	h, fr := setupLocalInvite(t, f.rooms)
	if mode == "cluster" {
		h, fr = setupClusterInvite(t, f.app, f.loc)
		h.rooms = WithOwnerBindCheck(h.rooms, remoteOwnerBindCheck{room.NewBindRemote(f.rooms)})
	}
	befriendHandler(t, fr, "alice", "carol")
	f.h = h
}

func (f *ownerInviteFixture) invite() (*InviteResp, error) {
	return f.h.Invite(f.ctx, &InviteReq{RoomID: f.roomID, UID: "carol"})
}

func (f *ownerInviteFixture) requireNoInvite(t *testing.T) {
	t.Helper()
	carolCtx, _ := inviteBoundStub("carol")
	list, err := f.h.List(carolCtx)
	if err != nil || list.Code != 200 || len(list.Invites) != 0 {
		t.Fatalf("refused owner invite must not be stored: %+v err=%v", list, err)
	}
}

func TestBoundOwnerOutsideGroupCannotInvite(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		t.Run(mode, func(t *testing.T) {
			f := newOwnerInviteFixture(t, mode)
			if err := f.app.GroupRemoveMember(context.Background(), room.InstanceGroup(f.roomID), "alice"); err != nil {
				t.Fatal(err)
			}
			if f.sess.Get(room.SessionInstRoomID) != f.roomID {
				t.Fatalf("owner session should still be bound, got %v", f.sess.Get(room.SessionInstRoomID))
			}
			inv, err := f.invite()
			if err != nil || inv.Code != 403 || inv.Msg != "not room member" {
				t.Fatalf("owner outside the group must not invite: %+v err=%v", inv, err)
			}
			f.requireNoInvite(t)

			if re, err := f.rooms.Enter(f.ctx, &room.EnterReq{RoomID: f.roomID}); err != nil || re.Code != 200 {
				t.Fatalf("re-enter: %+v err=%v", re, err)
			}
			if inv, err := f.invite(); err != nil || inv.Code != 200 {
				t.Fatalf("re-entered owner should invite: %+v err=%v", inv, err)
			}
		})
	}
}

func TestOwnerInviteMembershipLookupFailure(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		t.Run(mode, func(t *testing.T) {
			f := newOwnerInviteFixture(t, mode)
			f.app.containsErr = errors.New("group lookup failed")
			if inv, err := f.invite(); !errors.Is(err, f.app.containsErr) {
				t.Fatalf("membership lookup error must fail invite: %+v err=%v", inv, err)
			}
			f.requireNoInvite(t)

			f.app.containsErr = nil
			if err := f.app.GroupDelete(context.Background(), room.InstanceGroup(f.roomID)); err != nil {
				t.Fatal(err)
			}
			if inv, err := f.invite(); err != nil || inv.Code != 403 || inv.Msg != "not room member" {
				t.Fatalf("deleted group must count as not a member: %+v err=%v", inv, err)
			}
			f.requireNoInvite(t)
		})
	}
}

func TestRecoveredOwnerInviteRequiresMembership(t *testing.T) {
	for _, mode := range []string{"local", "cluster"} {
		t.Run(mode, func(t *testing.T) {
			f := newOwnerInviteFixture(t, mode)
			f.rooms = room.New(f.app, "connector", nil)
			f.rooms.SetLocator(f.loc)
			if err := f.rooms.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			f.attach(t, mode)
			if inv, err := f.invite(); err != nil || inv.Code != 200 {
				t.Fatalf("recovered bound member owner should invite: %+v err=%v", inv, err)
			}

			f.attach(t, mode)
			if err := f.app.GroupRemoveMember(context.Background(), room.InstanceGroup(f.roomID), "alice"); err != nil {
				t.Fatal(err)
			}
			if inv, err := f.invite(); err != nil || inv.Code != 403 || inv.Msg != "not room member" {
				t.Fatalf("recovered owner outside the group must not invite: %+v err=%v", inv, err)
			}
			f.requireNoInvite(t)
		})
	}
}
