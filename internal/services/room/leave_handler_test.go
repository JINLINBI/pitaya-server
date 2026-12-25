package room

import (
	"context"
	"testing"
)

// simulateFrontendLeave 复现 connector SessionClose 退组：大厅必退；实例房取会话当前房。
// 若实现还在会话上留下断线补退键，一并退组。
func simulateFrontendLeave(s *stubSession, app *fakeApp) {
	if s == nil || app == nil {
		return
	}
	uid := s.UID()
	ctx := context.Background()
	_ = app.GroupRemoveMember(ctx, LobbyGroup, uid)
	seen := map[string]struct{}{}
	for _, key := range []string{SessionInstRoomID, "inst_leave_room_id"} {
		v := s.Get(key)
		roomID, _ := v.(string)
		if roomID == "" {
			continue
		}
		if _, ok := seen[roomID]; ok {
			continue
		}
		seen[roomID] = struct{}{}
		_ = app.GroupRemoveMember(ctx, InstanceGroup(roomID), uid)
	}
}

func TestExitRemoveFailKeepsBindSoDisconnectCanLeave(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(NewMemoryLocator())

	ownerCtx, _ := boundStub("alice")
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := boundStub("bob")
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("enter: %+v err=%v", ent, err)
	}

	app.removeMemberErr = errString("group remove failed")
	left, err := r.Exit(bobCtx, &ExitReq{RoomID: created.RoomID})
	if err == nil && (left == nil || left.Code == 200) {
		t.Fatalf("failed GroupRemoveMember must not report a successful exit: %+v err=%v", left, err)
	}
	if got := bobSess.Get(SessionInstRoomID); got != created.RoomID {
		t.Fatalf("failed exit must keep session room id for disconnect cleanup, got %v", got)
	}
	if rid := r.uidRoom["bob"]; rid != created.RoomID {
		t.Fatalf("failed exit must keep uidRoom, got %q", rid)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), "bob")
	if err != nil || !in {
		t.Fatalf("failed exit should leave membership until a later remove succeeds in=%v err=%v", in, err)
	}

	app.removeMemberErr = nil
	simulateFrontendLeave(bobSess, app)
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), "bob")
	if err != nil || in {
		t.Fatalf("disconnect after failed exit must remove leftover instance membership in=%v err=%v", in, err)
	}

	retry, err := r.Exit(bobCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("retry exit after leftover disconnect cleanup: %+v err=%v", retry, err)
	}
}

func TestFailedEnterUnbindRemoveFailDisconnectRemovesLeftover(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, ownerSess := boundStub("alice")
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = "bob"
	app.removeMemberErr = errString("group remove failed")
	joinerCtx, joinerSess := boundStub("bob")
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" || joinerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound room=%v server=%v", joinerSess.Get(SessionInstRoomID), joinerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom["bob"]; rid != "" {
		t.Fatalf("failed Enter must not leave joiner uidRoom bound, got %q", rid)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), "bob")
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	app.removeMemberErr = nil
	simulateFrontendLeave(joinerSess, app)
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), "bob")
	if err != nil || in {
		t.Fatalf("disconnect after failed unbind remove must clear leftover instance membership in=%v err=%v", in, err)
	}

	if ownerSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("existing owner must stay bound, got %v", ownerSess.Get(SessionInstRoomID))
	}
	inOwner, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), "alice")
	if err != nil || !inOwner {
		t.Fatalf("existing owner must stay in the room in=%v err=%v", inOwner, err)
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("disconnect cleanup of a leftover joiner must not drop a room that still has members")
	}
}
