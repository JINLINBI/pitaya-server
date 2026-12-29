package room

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/topfreegames/pitaya/v3/pkg/config"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/groups"
)

// realGroupsApp 使用 Pitaya MemoryGroupService，仅对 GroupMembers 与 GroupRemoveMember 注入故障。
type realGroupsApp struct {
	*groups.MemoryGroupService
	t               *testing.T
	failMembersCall int // 大于 0 时，第 failMembersCall 次 GroupMembers 失败
	membersErr      error
	removeMemberErr error
}

func newRealGroupsApp(t *testing.T) *realGroupsApp {
	t.Helper()
	svc := groups.NewMemoryGroupService(config.MemoryGroupConfig{TickDuration: time.Minute})
	return &realGroupsApp{MemoryGroupService: svc, t: t, membersErr: errors.New("group members failed")}
}

func (a *realGroupsApp) GetServerID() string { return "room-10" }

func (a *realGroupsApp) GroupCreate(ctx context.Context, groupName string) error {
	if err := a.MemoryGroupService.GroupCreate(ctx, groupName); err != nil {
		return err
	}
	// MemoryGroupService 的数据是进程级共享的，测试结束时清掉。
	a.t.Cleanup(func() { _ = a.MemoryGroupService.GroupDelete(context.Background(), groupName) })
	return nil
}

func (a *realGroupsApp) GroupMembers(ctx context.Context, groupName string) ([]string, error) {
	if a.failMembersCall > 0 {
		a.failMembersCall--
		if a.failMembersCall == 0 {
			return nil, a.membersErr
		}
	}
	return a.MemoryGroupService.GroupMembers(ctx, groupName)
}

func (a *realGroupsApp) GroupRemoveMember(ctx context.Context, groupName, uid string) error {
	if a.removeMemberErr != nil {
		return a.removeMemberErr
	}
	return a.MemoryGroupService.GroupRemoveMember(ctx, groupName, uid)
}

func (a *realGroupsApp) GroupBroadcast(context.Context, string, string, string, interface{}) error {
	return nil
}

func (a *realGroupsApp) SendPushToUsers(string, interface{}, []string, string) ([]string, error) {
	return nil, nil
}

func (a *realGroupsApp) requireMember(t *testing.T, group, uid string) {
	t.Helper()
	in, err := a.GroupContainsMember(context.Background(), group, uid)
	if err != nil || !in {
		t.Fatalf("%s should be in %s: in=%v err=%v", uid, group, in, err)
	}
}

func createRealGroupsRoom(t *testing.T, r *Room) string {
	t.Helper()
	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	return created.RoomID
}

func requireUnbound(t *testing.T, r *Room, s *stubSession) {
	t.Helper()
	if got := sessionInstRoomID(s); got != "" {
		t.Fatalf("session should be unbound, got %q", got)
	}
	if got := sessionString(s, SessionInstServerID); got != "" {
		t.Fatalf("session server id should be cleared, got %q", got)
	}
	if rid := r.uidRoom[s.UID()]; rid != "" {
		t.Fatalf("uidRoom should be cleared, got %q", rid)
	}
}

func setupRealGroupsLeftover(t *testing.T) (*realGroupsApp, *Room, context.Context, *stubSession, string) {
	t.Helper()
	app := newRealGroupsApp(t)
	r := New(app, "connector", nil)
	roomID := createRealGroupsRoom(t, r)

	bobCtx, bobSess := boundStub(t, bobID)
	app.failMembersCall = 2
	app.removeMemberErr = errors.New("group remove failed")
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID}); !errors.Is(err, app.membersErr) {
		t.Fatalf("enter should fail on second GroupMembers: %+v err=%v", ent, err)
	}
	app.requireMember(t, InstanceGroup(roomID), bobID)
	requireUnbound(t, r, bobSess)
	app.removeMemberErr = nil
	return app, r, bobCtx, bobSess, roomID
}

func TestLeftoverMemberRetryEnterWithRealGroups(t *testing.T) {
	t.Run("leftover retry binds", func(t *testing.T) {
		app, r, bobCtx, bobSess, roomID := setupRealGroupsLeftover(t)
		if err := app.GroupAddMember(context.Background(), InstanceGroup(roomID), bobID); !errors.Is(err, constants.ErrMemberAlreadyExists) {
			t.Fatalf("real Groups should reject duplicate member, err=%v", err)
		}
		ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID})
		if err != nil || ent.Code != 200 {
			t.Fatalf("leftover retry enter: %+v err=%v", ent, err)
		}
		if got := sessionInstRoomID(bobSess); got != roomID {
			t.Fatalf("leftover retry should bind room %q, got %q", roomID, got)
		}
	})

	t.Run("already bound reenter", func(t *testing.T) {
		app := newRealGroupsApp(t)
		r := New(app, "connector", nil)
		roomID := createRealGroupsRoom(t, r)
		bobCtx, bobSess := boundStub(t, bobID)
		for i := 0; i < 2; i++ {
			ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID})
			if err != nil || ent.Code != 200 {
				t.Fatalf("enter #%d: %+v err=%v", i+1, ent, err)
			}
		}
		if got := sessionInstRoomID(bobSess); got != roomID {
			t.Fatalf("reenter should keep bind %q, got %q", roomID, got)
		}

		app.failMembersCall = 2
		if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID}); !errors.Is(err, app.membersErr) {
			t.Fatalf("reenter should fail on second GroupMembers: %+v err=%v", ent, err)
		}
		if got := sessionInstRoomID(bobSess); got != roomID {
			t.Fatalf("already bound member should keep bind after failed reenter, got %q", got)
		}
		app.requireMember(t, InstanceGroup(roomID), bobID)
	})

	t.Run("already in lobby rejoin", func(t *testing.T) {
		app := newRealGroupsApp(t)
		r := New(app, "connector", nil)
		r.Init()
		ctx, _ := boundStub(t, aliceID)
		for i := 0; i < 2; i++ {
			joined, err := r.Join(ctx)
			if err != nil || joined.Code != 200 {
				t.Fatalf("join #%d: %+v err=%v", i+1, joined, err)
			}
		}
		members, err := app.GroupMembers(ctx, LobbyGroup)
		if err != nil || len(members) != 1 || members[0] != aliceID {
			t.Fatalf("lobby members: %v err=%v", members, err)
		}
	})

	t.Run("failed leftover retry stays unbound", func(t *testing.T) {
		for _, removeFails := range []bool{true, false} {
			app, r, bobCtx, bobSess, roomID := setupRealGroupsLeftover(t)
			app.failMembersCall = 2
			if removeFails {
				app.removeMemberErr = errors.New("group remove failed")
			}
			if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID}); !errors.Is(err, app.membersErr) {
				t.Fatalf("leftover retry should fail on second GroupMembers: %+v err=%v", ent, err)
			}
			requireUnbound(t, r, bobSess)
			if removeFails {
				app.requireMember(t, InstanceGroup(roomID), bobID)
				if got := sessionInstLeaveRoomID(bobSess); got != roomID {
					t.Fatalf("leftover member should keep leave marker %q, got %q", roomID, got)
				}
			}
		}
	})
}

func TestEnterAndJoinPropagateOtherAddMemberErrors(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()
	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	addErr := errors.New("group add member failed")
	app.addMemberErr = addErr
	bobCtx, bobSess := boundStub(t, bobID)
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); !errors.Is(err, addErr) {
		t.Fatalf("enter should propagate add error: %+v err=%v", ent, err)
	}
	requireUnbound(t, r, bobSess)
	if joined, err := r.Join(bobCtx); !errors.Is(err, addErr) {
		t.Fatalf("join should propagate add error: %+v err=%v", joined, err)
	}
}

type onCloseCountSession struct {
	*stubSession
	onClose int
}

func (s *onCloseCountSession) OnClose(func()) error {
	s.onClose++
	return nil
}

func countOnClose(s *stubSession) (context.Context, *onCloseCountSession) {
	c := &onCloseCountSession{stubSession: s}
	return context.WithValue(context.Background(), constants.SessionCtxKey, c), c
}

func TestReentryDoesNotRepeatOnCloseOrNewUser(t *testing.T) {
	t.Run("bound enter", func(t *testing.T) {
		app := newFakeApp("room-10")
		r := New(app, "connector", nil)
		roomID := createRealGroupsRoom(t, r)
		_, bob := boundStub(t, bobID)
		ctx, sess := countOnClose(bob)
		for i := 0; i < 2; i++ {
			if ent, err := r.Enter(ctx, &EnterReq{RoomID: roomID}); err != nil || ent.Code != 200 {
				t.Fatalf("enter #%d: %+v err=%v", i+1, ent, err)
			}
		}
		if sess.onClose != 1 || app.broadcastCount("onNewUser") != 1 {
			t.Fatalf("reentry repeated side effects: onClose=%d onNewUser=%d", sess.onClose, app.broadcastCount("onNewUser"))
		}
	})

	t.Run("leftover rebind", func(t *testing.T) {
		app, r, _, bob, roomID := setupLeftoverLeaveMarkerInRoomA(t)
		ctx, sess := countOnClose(bob)
		if ent, err := r.Enter(ctx, &EnterReq{RoomID: roomID}); err != nil || ent.Code != 200 {
			t.Fatalf("leftover rebind: %+v err=%v", ent, err)
		}
		if sess.onClose != 1 || app.broadcastCount("onNewUser") != 1 {
			t.Fatalf("leftover rebind should behave like a new entry: onClose=%d onNewUser=%d", sess.onClose, app.broadcastCount("onNewUser"))
		}
	})

	t.Run("lobby rejoin", func(t *testing.T) {
		app := newFakeApp("room-10")
		r := New(app, "connector", nil)
		r.Init()
		_, alice := boundStub(t, aliceID)
		ctx, sess := countOnClose(alice)
		for i := 0; i < 2; i++ {
			if joined, err := r.Join(ctx); err != nil || joined.Code != 200 {
				t.Fatalf("join #%d: %+v err=%v", i+1, joined, err)
			}
		}
		if sess.onClose != 1 || app.broadcastCount("onNewUser") != 1 {
			t.Fatalf("rejoin repeated side effects: onClose=%d onNewUser=%d", sess.onClose, app.broadcastCount("onNewUser"))
		}
	})
}
