package room

import (
	"context"
	"errors"
	"testing"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

// deletedGroupApp 在真实 MemoryGroupService 上注入成员查询故障，或在退组前模拟成员/Group 已消失。
type deletedGroupApp struct {
	*realGroupsApp
	containsErr  error
	beforeRemove func(ctx context.Context, groupName, uid string)
	removeResult error
}

func newDeletedGroupApp(t *testing.T) *deletedGroupApp {
	t.Helper()
	return &deletedGroupApp{realGroupsApp: newRealGroupsApp(t)}
}

func (a *deletedGroupApp) GroupContainsMember(ctx context.Context, groupName, uid string) (bool, error) {
	if a.containsErr != nil {
		return false, a.containsErr
	}
	return a.realGroupsApp.GroupContainsMember(ctx, groupName, uid)
}

func (a *deletedGroupApp) GroupRemoveMember(ctx context.Context, groupName, uid string) error {
	if a.beforeRemove != nil {
		a.beforeRemove(ctx, groupName, uid)
	}
	a.removeResult = a.realGroupsApp.GroupRemoveMember(ctx, groupName, uid)
	return a.removeResult
}

func (a *deletedGroupApp) requireGroupGone(t *testing.T, roomID string) {
	t.Helper()
	if _, err := a.MemoryGroupService.GroupContainsMember(context.Background(), InstanceGroup(roomID), bobID); !errors.Is(err, constants.ErrGroupNotFound) {
		t.Fatalf("group for %s should be gone, err=%v", roomID, err)
	}
}

func mustCreateRoom(t *testing.T, r *Room, ctx context.Context) string {
	t.Helper()
	created, err := r.Create(ctx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	return created.RoomID
}

func mustEnterRoom(t *testing.T, r *Room, ctx context.Context, roomID string) {
	t.Helper()
	if ent, err := r.Enter(ctx, &EnterReq{RoomID: roomID}); err != nil || ent.Code != 200 {
		t.Fatalf("enter %s: %+v err=%v", roomID, ent, err)
	}
}

func mustExitRoom(t *testing.T, r *Room, ctx context.Context, roomID string) {
	t.Helper()
	if ex, err := r.Exit(ctx, &ExitReq{RoomID: roomID}); err != nil || ex.Code != 200 {
		t.Fatalf("exit %s: %+v err=%v", roomID, ex, err)
	}
}

// bindAnotherRoom 让 ctx 对应的会话 Create 或 Enter 另一间房，并断言绑定到新房。
func bindAnotherRoom(t *testing.T, r *Room, ctx context.Context, s *stubSession, op string) {
	t.Helper()
	var want string
	if op == "create" {
		want = mustCreateRoom(t, r, ctx)
	} else {
		ownerCtx, _ := boundStub(t, carolID)
		want = mustCreateRoom(t, r, ownerCtx)
		mustEnterRoom(t, r, ctx, want)
	}
	if got := sessionInstRoomID(s); got != want {
		t.Fatalf("%s should bind %q, got %q", op, want, got)
	}
	if got := r.uidRoom[s.UID()]; got != want {
		t.Fatalf("%s should map uidRoom to %q, got %q", op, want, got)
	}
}

func TestDeletedGroupClearsStaleBindWithRealGroups(t *testing.T) {
	for _, op := range []string{"create", "enter"} {
		t.Run("stale session bind before "+op, func(t *testing.T) {
			app := newDeletedGroupApp(t)
			r := New(app, "connector", nil)
			ownerCtx, _ := boundStub(t, aliceID)
			roomID := mustCreateRoom(t, r, ownerCtx)
			bobCtx, bob := boundStub(t, bobID)
			mustEnterRoom(t, r, bobCtx, roomID)

			// 踢人已退组但清绑定失败，随后房主离开，房间被回收。
			clearErr := errors.New("clear bind failed")
			r.SetTargetBindClearer(stubTargetClearer{err: clearErr})
			if k, err := r.Kick(ownerCtx, &KickReq{RoomID: roomID, UID: bobID}); !errors.Is(err, clearErr) {
				t.Fatalf("kick should fail clearing bind: %+v err=%v", k, err)
			}
			mustExitRoom(t, r, ownerCtx, roomID)
			app.requireGroupGone(t, roomID)
			if got := sessionInstRoomID(bob); got != roomID {
				t.Fatalf("setup should leave stale bind %q, got %q", roomID, got)
			}

			bindAnotherRoom(t, r, bobCtx, bob, op)
		})

		t.Run("stale uidRoom before "+op, func(t *testing.T) {
			app := newDeletedGroupApp(t)
			r := New(app, "connector", nil)
			ownerCtx, _ := boundStub(t, aliceID)
			roomID := mustCreateRoom(t, r, ownerCtx)
			oldCtx, oldBob := boundStub(t, bobID)
			mustEnterRoom(t, r, oldCtx, roomID)

			// 断线只退组，uidRoom 仍指向旧房；房主离开后房间被回收。
			removeFrontendSessionGroups(app, oldBob)
			mustExitRoom(t, r, ownerCtx, roomID)
			app.requireGroupGone(t, roomID)
			if got := r.uidRoom[bobID]; got != roomID {
				t.Fatalf("setup should leave stale uidRoom %q, got %q", roomID, got)
			}

			bobCtx, bob := boundStub(t, bobID)
			bindAnotherRoom(t, r, bobCtx, bob, op)
		})

		t.Run("stale leave marker after "+op, func(t *testing.T) {
			app := newDeletedGroupApp(t)
			r := New(app, "connector", nil)
			ownerCtx, _ := boundStub(t, aliceID)
			roomID := mustCreateRoom(t, r, ownerCtx)
			bobCtx, bob := boundStub(t, bobID)

			app.failMembersCall = 2
			app.removeMemberErr = errors.New("group remove failed")
			if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID}); !errors.Is(err, app.membersErr) {
				t.Fatalf("enter should fail on second GroupMembers: %+v err=%v", ent, err)
			}
			app.removeMemberErr = nil
			if got := sessionInstLeaveRoomID(bob); got != roomID {
				t.Fatalf("setup should leave marker %q, got %q", roomID, got)
			}

			// 旧房被回收，补退标记仍指向已删除的 Group。
			if err := app.MemoryGroupService.GroupRemoveMember(context.Background(), InstanceGroup(roomID), bobID); err != nil {
				t.Fatal(err)
			}
			mustExitRoom(t, r, ownerCtx, roomID)
			app.requireGroupGone(t, roomID)

			bindAnotherRoom(t, r, bobCtx, bob, op)
			if got := sessionInstLeaveRoomID(bob); got != "" {
				t.Fatalf("leave marker for deleted group should be cleared, got %q", got)
			}
		})
	}
}

func TestOtherContainsErrorsKeepInstanceStateWithRealGroups(t *testing.T) {
	app := newDeletedGroupApp(t)
	r := New(app, "connector", nil)
	ownerCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, ownerCtx)
	bobCtx, bob := boundStub(t, bobID)
	mustEnterRoom(t, r, bobCtx, roomID)
	if err := app.MemoryGroupService.GroupRemoveMember(context.Background(), InstanceGroup(roomID), bobID); err != nil {
		t.Fatal(err)
	}
	mustExitRoom(t, r, ownerCtx, roomID)
	app.requireGroupGone(t, roomID)

	app.containsErr = context.DeadlineExceeded
	if created, err := r.Create(bobCtx, &CreateReq{}); err != nil || created.Code != 409 {
		t.Fatalf("create should keep state on transient error: %+v err=%v", created, err)
	}
	if got := sessionInstRoomID(bob); got != roomID {
		t.Fatalf("session bind should be kept, got %q", got)
	}
	if got := r.uidRoom[bobID]; got != roomID {
		t.Fatalf("uidRoom should be kept, got %q", got)
	}

	_, other := boundStub(t, daveID)
	_ = other.Set(SessionInstRoomID, "current-room")
	_ = other.Set(SessionInstLeaveRoomID, roomID)
	r.reconcileLeaveMarkerAfterSuccessfulBind(context.Background(), other)
	if got := sessionInstLeaveRoomID(other); got != roomID {
		t.Fatalf("leave marker should be kept on transient error, got %q", got)
	}
}

func TestUnbindAlreadyRemovedLeavesNoMarkerWithRealGroups(t *testing.T) {
	cases := []struct {
		name string
		want error
		drop func(a *deletedGroupApp, ctx context.Context, groupName, uid string) error
	}{
		{"member already removed", constants.ErrMemberNotFound, func(a *deletedGroupApp, ctx context.Context, groupName, uid string) error {
			return a.MemoryGroupService.GroupRemoveMember(ctx, groupName, uid)
		}},
		{"group already deleted", constants.ErrGroupNotFound, func(a *deletedGroupApp, ctx context.Context, groupName, _ string) error {
			return a.MemoryGroupService.GroupDelete(ctx, groupName)
		}},
	}
	for _, tc := range cases {
		for _, op := range []string{"create", "enter"} {
			t.Run(tc.name+" on failed "+op, func(t *testing.T) {
				app := newDeletedGroupApp(t)
				r := New(app, "connector", nil)
				bobCtx, bob := boundStub(t, bobID)
				roomID := ""
				if op == "enter" {
					roomID = createRealGroupsRoom(t, r)
				}
				app.beforeRemove = func(ctx context.Context, groupName, uid string) {
					if err := tc.drop(app, ctx, groupName, uid); err != nil {
						t.Fatal(err)
					}
				}

				var err error
				if op == "create" {
					app.failMembersCall = 1
					_, err = r.Create(bobCtx, &CreateReq{})
				} else {
					app.failMembersCall = 2
					_, err = r.Enter(bobCtx, &EnterReq{RoomID: roomID})
				}
				if !errors.Is(err, app.membersErr) {
					t.Fatalf("%s should fail on GroupMembers, err=%v", op, err)
				}
				if !errors.Is(app.removeResult, tc.want) {
					t.Fatalf("real Groups should return %v, got %v", tc.want, app.removeResult)
				}
				requireUnbound(t, r, bob)
				if got := sessionInstLeaveRoomID(bob); got != "" {
					t.Fatalf("already removed member should not keep leave marker, got %q", got)
				}
			})
		}
	}

	t.Run("previous marker for another room is kept", func(t *testing.T) {
		app := newDeletedGroupApp(t)
		r := New(app, "connector", nil)
		roomID := createRealGroupsRoom(t, r)
		bobCtx, bob := boundStub(t, bobID)
		_ = bob.Set(SessionInstLeaveRoomID, "older-room")
		r.unbindInstanceMember(bobCtx, bob, bobID, roomID, InstanceGroup(roomID))
		if got := sessionInstLeaveRoomID(bob); got != "older-room" {
			t.Fatalf("previous leave marker should be kept, got %q", got)
		}
	})

	t.Run("other remove errors keep marker", func(t *testing.T) {
		app := newDeletedGroupApp(t)
		r := New(app, "connector", nil)
		roomID := createRealGroupsRoom(t, r)
		bobCtx, bob := boundStub(t, bobID)
		app.failMembersCall = 2
		app.removeMemberErr = context.DeadlineExceeded
		if _, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID}); !errors.Is(err, app.membersErr) {
			t.Fatalf("enter should fail on GroupMembers, err=%v", err)
		}
		requireUnbound(t, r, bob)
		if got := sessionInstLeaveRoomID(bob); got != roomID {
			t.Fatalf("failed remove should keep leave marker %q, got %q", roomID, got)
		}
	})
}
