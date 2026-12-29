package room

import (
	"context"
	"testing"
)

func disconnectInstanceRooms(s *stubSession) []string {
	seen := map[string]struct{}{}
	var rooms []string
	for _, key := range []string{SessionInstRoomID, SessionInstLeaveRoomID} {
		roomID := sessionString(s, key)
		if roomID == "" {
			continue
		}
		if _, ok := seen[roomID]; ok {
			continue
		}
		seen[roomID] = struct{}{}
		rooms = append(rooms, roomID)
	}
	return rooms
}

func setupLeftoverLeaveMarkerInRoomA(t *testing.T) (*fakeApp, *Room, context.Context, *stubSession, string) {
	t.Helper()
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create A: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	app.removeMemberErr = errString("group remove failed")
	joinerCtx, joinerSess := boundStub(t, bobID)
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter A should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound, got %v", joinerSess.Get(SessionInstRoomID))
	}
	if got := sessionInstLeaveRoomID(joinerSess); got != created.RoomID {
		t.Fatalf("failed Enter rollback must keep leave marker for A, got %q", got)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover membership in A in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	app.removeMemberErr = nil
	return app, r, joinerCtx, joinerSess, created.RoomID
}

func setupStaleLeaveMarkerAfterLeavingRoomA(t *testing.T) (*fakeApp, *Room, context.Context, *stubSession, string) {
	t.Helper()
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create A: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	app.removeMemberErr = errString("group remove failed")
	joinerCtx, joinerSess := boundStub(t, bobID)
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter A should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound, got %v", joinerSess.Get(SessionInstRoomID))
	}
	if got := sessionInstLeaveRoomID(joinerSess); got != created.RoomID {
		t.Fatalf("failed Enter rollback must keep leave marker for A, got %q", got)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover membership in A in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	app.removeMemberErr = nil
	if err := app.GroupRemoveMember(context.Background(), InstanceGroup(created.RoomID), bobID); err != nil {
		t.Fatalf("leave A after leftover rollback: %v", err)
	}
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || in {
		t.Fatalf("player must no longer be in A before entering B in=%v err=%v", in, err)
	}
	if got := sessionInstLeaveRoomID(joinerSess); got != created.RoomID {
		t.Fatalf("stale leave marker for A must still be present after leaving A, got %q", got)
	}
	return app, r, joinerCtx, joinerSess, created.RoomID
}

func succeedCreateOrEnterRoomB(t *testing.T, r *Room, bobCtx context.Context, createB bool) string {
	t.Helper()
	if createB {
		created, err := r.Create(bobCtx, &CreateReq{})
		if err != nil || created.Code != 200 || created.RoomID == "" {
			t.Fatalf("successful Create B: %+v err=%v", created, err)
		}
		return created.RoomID
	}
	carolCtx, _ := boundStub(t, carolID)
	created, err := r.Create(carolCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("carol create B: %+v err=%v", created, err)
	}
	ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || ent.Code != 200 {
		t.Fatalf("successful Enter B: %+v err=%v", ent, err)
	}
	return created.RoomID
}

func TestLeftoverMembershipStillCleanedAfterSuccessfulCreateOrEnterOtherRoom(t *testing.T) {
	for _, tc := range []struct {
		name    string
		createB bool
	}{
		{name: "create", createB: true},
		{name: "enter", createB: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, r, bobCtx, bobSess, roomA := setupLeftoverLeaveMarkerInRoomA(t)
			inA, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomA), bobID)
			if err != nil || !inA {
				t.Fatalf("setup must keep leftover membership in A in=%v err=%v", inA, err)
			}

			roomB := succeedCreateOrEnterRoomB(t, r, bobCtx, tc.createB)
			if roomB == "" || roomB == roomA {
				t.Fatalf("room B must be a different room from A, A=%s B=%s", roomA, roomB)
			}
			if got := sessionInstRoomID(bobSess); got != roomB {
				t.Fatalf("successful Create/Enter must bind current room B, got %q", got)
			}
			inA, err = app.GroupContainsMember(context.Background(), InstanceGroup(roomA), bobID)
			if err != nil || !inA {
				t.Fatalf("successful Create/Enter of B must not itself drop leftover membership in A in=%v err=%v", inA, err)
			}

			left := disconnectInstanceRooms(bobSess)
			removeFrontendSessionGroups(app, bobSess)

			inA, err = app.GroupContainsMember(context.Background(), InstanceGroup(roomA), bobID)
			if err != nil {
				t.Fatalf("contains A: %v", err)
			}
			if inA {
				t.Fatalf("disconnect must still remove leftover membership from room A; hook rooms=%v", left)
			}
			inB, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomB), bobID)
			if err != nil {
				t.Fatalf("contains B: %v", err)
			}
			if inB {
				t.Fatalf("disconnect must still remove the player from current room B; hook rooms=%v", left)
			}
		})
	}
}

func TestStaleLeaveMarkerDoesNotLeaveOldRoomAfterSuccessfulCreateOrEnter(t *testing.T) {
	for _, tc := range []struct {
		name    string
		createB bool
	}{
		{name: "create", createB: true},
		{name: "enter", createB: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, r, bobCtx, bobSess, roomA := setupStaleLeaveMarkerAfterLeavingRoomA(t)

			var roomB string
			if tc.createB {
				created, err := r.Create(bobCtx, &CreateReq{})
				if err != nil || created.Code != 200 || created.RoomID == "" {
					t.Fatalf("successful Create B: %+v err=%v", created, err)
				}
				roomB = created.RoomID
			} else {
				carolCtx, _ := boundStub(t, carolID)
				created, err := r.Create(carolCtx, &CreateReq{})
				if err != nil || created.Code != 200 || created.RoomID == "" {
					t.Fatalf("carol create B: %+v err=%v", created, err)
				}
				ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID})
				if err != nil || ent.Code != 200 {
					t.Fatalf("successful Enter B: %+v err=%v", ent, err)
				}
				roomB = created.RoomID
			}
			if roomB == "" || roomB == roomA {
				t.Fatalf("room B must be a different room from A, A=%s B=%s", roomA, roomB)
			}
			if got := sessionInstRoomID(bobSess); got != roomB {
				t.Fatalf("successful Create/Enter must bind current room B, got %q", got)
			}

			// 断线前把玩家加回 A 的 Group：只探测陈旧 leave 标记会不会把已离开 A 的人再退一次。
			if err := app.GroupAddMember(context.Background(), InstanceGroup(roomA), bobID); err != nil {
				t.Fatalf("probe membership in A: %v", err)
			}

			left := disconnectInstanceRooms(bobSess)
			removeFrontendSessionGroups(app, bobSess)

			inA, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomA), bobID)
			if err != nil {
				t.Fatalf("contains A: %v", err)
			}
			if !inA {
				t.Fatalf("disconnect must not remove the player from room A solely because of the stale leave marker; hook rooms=%v", left)
			}
			inB, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomB), bobID)
			if err != nil {
				t.Fatalf("contains B: %v", err)
			}
			if inB {
				t.Fatalf("disconnect must still remove the player from current room B; hook rooms=%v", left)
			}
		})
	}
}

func TestSuccessfulReenterSameRoomStillDisconnectsCurrentRoom(t *testing.T) {
	app, r, bobCtx, bobSess, roomA := setupStaleLeaveMarkerAfterLeavingRoomA(t)

	ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomA})
	if err != nil || ent.Code != 200 {
		t.Fatalf("successful re-enter of A: %+v err=%v", ent, err)
	}
	if got := sessionInstRoomID(bobSess); got != roomA {
		t.Fatalf("successful Enter must bind current room A, got %q", got)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomA), bobID)
	if err != nil || !in {
		t.Fatalf("successful re-enter must put bob back in A in=%v err=%v", in, err)
	}

	removeFrontendSessionGroups(app, bobSess)
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(roomA), bobID)
	if err != nil || in {
		t.Fatalf("disconnect after successful re-enter must still leave current room A in=%v err=%v", in, err)
	}
}

func TestFailedEnterDoesNotClearPreviousLeaveMarker(t *testing.T) {
	app, r, bobCtx, bobSess, roomA := setupStaleLeaveMarkerAfterLeavingRoomA(t)
	if err := app.GroupAddMember(context.Background(), InstanceGroup(roomA), bobID); err != nil {
		t.Fatalf("restore leftover membership in A: %v", err)
	}

	carolCtx, _ := boundStub(t, carolID)
	created, err := r.Create(carolCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("carol create B: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter B should fail when GroupMembers fails after add: %+v", ent)
	}
	if bobSess.Get(SessionInstRoomID) != "" {
		t.Fatalf("failed Enter B must not leave joiner session bound, got %v", bobSess.Get(SessionInstRoomID))
	}
	if got := sessionInstLeaveRoomID(bobSess); got != roomA {
		t.Fatalf("failed Enter B must keep previous leave marker for A, got %q", got)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	removeFrontendSessionGroups(app, bobSess)
	inA, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomA), bobID)
	if err != nil || inA {
		t.Fatalf("disconnect must still clean leftover membership in A via the kept leave marker in=%v err=%v", inA, err)
	}
}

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

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := boundStub(t, bobID)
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
	if rid := r.uidRoom[bobID]; rid != created.RoomID {
		t.Fatalf("failed exit must keep uidRoom, got %q", rid)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("failed exit should leave membership until a later remove succeeds in=%v err=%v", in, err)
	}

	app.removeMemberErr = nil
	simulateFrontendLeave(bobSess, app)
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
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

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	app.removeMemberErr = errString("group remove failed")
	joinerCtx, joinerSess := boundStub(t, bobID)
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" || joinerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound room=%v server=%v", joinerSess.Get(SessionInstRoomID), joinerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[bobID]; rid != "" {
		t.Fatalf("failed Enter must not leave joiner uidRoom bound, got %q", rid)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	app.removeMemberErr = nil
	simulateFrontendLeave(joinerSess, app)
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || in {
		t.Fatalf("disconnect after failed unbind remove must clear leftover instance membership in=%v err=%v", in, err)
	}

	if ownerSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("existing owner must stay bound, got %v", ownerSess.Get(SessionInstRoomID))
	}
	inOwner, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), aliceID)
	if err != nil || !inOwner {
		t.Fatalf("existing owner must stay in the room in=%v err=%v", inOwner, err)
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("disconnect cleanup of a leftover joiner must not drop a room that still has members")
	}
}

func TestFailedEnterUnbindLeftoverMemberCannotSay(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	r.Say(ownerCtx, &SayReq{RoomID: created.RoomID, Content: "owner before leftover"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("owner say broadcasts=%d", app.broadcastCount("onMessage"))
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	app.removeMemberErr = errString("group remove failed")
	joinerCtx, joinerSess := boundStub(t, bobID)
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" || joinerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound room=%v server=%v", joinerSess.Get(SessionInstRoomID), joinerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[bobID]; rid != "" {
		t.Fatalf("failed Enter must not leave joiner uidRoom bound, got %q", rid)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	app.removeMemberErr = nil
	r.Say(joinerCtx, &SayReq{RoomID: created.RoomID, Content: "leftover joiner must not talk"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("unbound leftover joiner must not say after failed Enter, broadcasts=%d", app.broadcastCount("onMessage"))
	}

	r.Say(ownerCtx, &SayReq{RoomID: created.RoomID, Content: "owner still in"})
	if app.broadcastCount("onMessage") != 2 {
		t.Fatalf("bound owner must still say after leftover Enter rollback, broadcasts=%d", app.broadcastCount("onMessage"))
	}
	if ownerSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("existing owner must stay bound, got %v", ownerSess.Get(SessionInstRoomID))
	}

	retry, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("joiner retry after leftover failed Enter: %+v err=%v", retry, err)
	}
	r.Say(joinerCtx, &SayReq{RoomID: created.RoomID, Content: "after successful retry"})
	if app.broadcastCount("onMessage") != 3 {
		t.Fatalf("successful re-enter must restore say, broadcasts=%d", app.broadcastCount("onMessage"))
	}
}

func TestFailedCreateUnbindLeftoverMemberCannotSay(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	app.membersErr = errString("group members failed")
	app.removeMemberErr = errString("group remove failed")
	r := New(app, "connector", nil)
	r.SetLocator(&failingDeleteLocator{Locator: loc})

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when GroupMembers fails after add: %+v", created)
	}
	if ownerSess.Get(SessionInstRoomID) != "" || ownerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Create must not leave creator session bound room=%v server=%v", ownerSess.Get(SessionInstRoomID), ownerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[aliceID]; rid != "" {
		t.Fatalf("failed Create must not leave uidRoom bound, got %q", rid)
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("failed rollback delete should leave the directory key, got %d", len(items))
	}
	roomID := items[0].RoomID
	if !r.owned.has(roomID) {
		t.Fatal("failed directory delete during Create rollback must keep the room owned")
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomID), aliceID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover creator membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.removeMemberErr = nil
	r.Say(ownerCtx, &SayReq{RoomID: roomID, Content: "leftover creator must not talk"})
	if app.broadcastCount("onMessage") != 0 {
		t.Fatalf("unbound leftover creator must not say after failed Create, broadcasts=%d", app.broadcastCount("onMessage"))
	}

	retry, err := r.Enter(ownerCtx, &EnterReq{RoomID: roomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("creator retry enter after leftover failed Create: %+v err=%v", retry, err)
	}
	r.Say(ownerCtx, &SayReq{RoomID: roomID, Content: "after successful retry"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("successful enter of kept room must restore say, broadcasts=%d", app.broadcastCount("onMessage"))
	}
}

func TestRecoveredBoundMemberCanSayWithoutUIDRoom(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r1 := New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r1.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := boundStub(t, bobID)
	if ent, err := r1.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rid := r2.uidRoom[aliceID]; rid != "" {
		t.Fatalf("recover must not rebuild uidRoom, got %q", rid)
	}
	if ownerSess.Get(SessionInstRoomID) != created.RoomID || bobSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("frontend sessions should still bind the room owner=%v bob=%v", ownerSess.Get(SessionInstRoomID), bobSess.Get(SessionInstRoomID))
	}

	r2.Say(ownerCtx, &SayReq{RoomID: created.RoomID, Content: "after recover"})
	r2.Say(bobCtx, &SayReq{RoomID: created.RoomID, Content: "bob after recover"})
	if app.broadcastCount("onMessage") != 2 {
		t.Fatalf("bound group members must still say after owner recover, broadcasts=%d", app.broadcastCount("onMessage"))
	}
}

func TestFailedCreateUnbindLeftoverOwnerCannotKick(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	app.membersErr = errString("group members failed")
	app.removeMemberErr = errString("group remove failed")
	r := New(app, "connector", nil)
	r.SetLocator(&failingDeleteLocator{Locator: loc})

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when GroupMembers fails after add: %+v", created)
	}
	if ownerSess.Get(SessionInstRoomID) != "" || ownerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Create must not leave creator session bound room=%v server=%v", ownerSess.Get(SessionInstRoomID), ownerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[aliceID]; rid != "" {
		t.Fatalf("failed Create must not leave uidRoom bound, got %q", rid)
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("failed rollback delete should leave the directory key, got %d", len(items))
	}
	roomID := items[0].RoomID
	if !r.owned.has(roomID) {
		t.Fatal("failed directory delete during Create rollback must keep the room owned")
	}
	if r.owned.owner(roomID) != aliceID {
		t.Fatalf("kept leftover room must still name the creator as owner, got %q", r.owned.owner(roomID))
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomID), aliceID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover creator membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.removeMemberErr = nil
	bobCtx, bobSess := boundStub(t, bobID)
	ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID})
	if err != nil || ent.Code != 200 {
		t.Fatalf("bob enter kept leftover room: %+v err=%v", ent, err)
	}

	kicked, err := r.Kick(ownerCtx, &KickReq{RoomID: roomID, UID: bobID})
	if err != nil || kicked == nil || kicked.Code == 200 {
		t.Fatalf("unbound leftover owner must not kick after failed Create: %+v err=%v", kicked, err)
	}
	inBob, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomID), bobID)
	if err != nil || !inBob {
		t.Fatalf("refused leftover kick must leave the target in the group in=%v err=%v", inBob, err)
	}
	if got := bobSess.Get(SessionInstRoomID); got != roomID {
		t.Fatalf("refused leftover kick must keep the target bind, got %v", got)
	}
	r.Say(bobCtx, &SayReq{RoomID: roomID, Content: "still in after leftover kick refuse"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("target must still say after refused leftover kick, broadcasts=%d", app.broadcastCount("onMessage"))
	}

	retry, err := r.Enter(ownerCtx, &EnterReq{RoomID: roomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("creator retry enter after leftover failed Create: %+v err=%v", retry, err)
	}
	if ownerSess.Get(SessionInstRoomID) != roomID {
		t.Fatalf("successful enter must restore owner bind, got %v", ownerSess.Get(SessionInstRoomID))
	}
	okKick, err := r.Kick(ownerCtx, &KickReq{RoomID: roomID, UID: bobID})
	if err != nil || okKick.Code != 200 {
		t.Fatalf("successfully entered bound owner must still kick: %+v err=%v", okKick, err)
	}
	inBob, err = app.GroupContainsMember(context.Background(), InstanceGroup(roomID), bobID)
	if err != nil || inBob {
		t.Fatalf("bound owner kick must remove the target in=%v err=%v", inBob, err)
	}
}

func TestRecoveredBoundOwnerCanKickWithoutUIDRoom(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r1 := New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r1.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, _ := boundStub(t, bobID)
	if ent, err := r1.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rid := r2.uidRoom[aliceID]; rid != "" {
		t.Fatalf("recover must not rebuild uidRoom, got %q", rid)
	}
	if ownerSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("frontend session should still bind the room, got %v", ownerSess.Get(SessionInstRoomID))
	}

	kicked, err := r2.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err != nil || kicked.Code != 200 {
		t.Fatalf("bound owner must still kick after recover: %+v err=%v", kicked, err)
	}
}

func TestFailedEnterUnbindLeftoverMemberCannotExit(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	app.removeMemberErr = errString("group remove failed")
	joinerCtx, joinerSess := boundStub(t, bobID)
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" || joinerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound room=%v server=%v", joinerSess.Get(SessionInstRoomID), joinerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[bobID]; rid != "" {
		t.Fatalf("failed Enter must not leave joiner uidRoom bound, got %q", rid)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	app.removeMemberErr = nil
	left, err := r.Exit(joinerCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || left == nil || left.Code == 200 {
		t.Fatalf("unbound leftover joiner must not exit by roomId after failed Enter: %+v err=%v", left, err)
	}
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("refused leftover exit must leave leftover membership in=%v err=%v", in, err)
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("refused leftover exit must not drop a room that still has members")
	}
	if ownerSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("existing owner must stay bound, got %v", ownerSess.Get(SessionInstRoomID))
	}
	r.Say(ownerCtx, &SayReq{RoomID: created.RoomID, Content: "owner still in after leftover exit refuse"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("bound owner must still say after refused leftover exit, broadcasts=%d", app.broadcastCount("onMessage"))
	}

	retry, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("joiner retry after leftover failed Enter: %+v err=%v", retry, err)
	}
	okExit, err := r.Exit(joinerCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || okExit.Code != 200 {
		t.Fatalf("successfully entered bound joiner must still exit: %+v err=%v", okExit, err)
	}
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || in {
		t.Fatalf("bound joiner exit must remove membership in=%v err=%v", in, err)
	}
}

func TestFailedCreateUnbindLeftoverMemberCannotExit(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	app.membersErr = errString("group members failed")
	app.removeMemberErr = errString("group remove failed")
	r := New(app, "connector", nil)
	r.SetLocator(&failingDeleteLocator{Locator: loc})

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when GroupMembers fails after add: %+v", created)
	}
	if ownerSess.Get(SessionInstRoomID) != "" || ownerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Create must not leave creator session bound room=%v server=%v", ownerSess.Get(SessionInstRoomID), ownerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[aliceID]; rid != "" {
		t.Fatalf("failed Create must not leave uidRoom bound, got %q", rid)
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("failed rollback delete should leave the directory key, got %d", len(items))
	}
	roomID := items[0].RoomID
	if !r.owned.has(roomID) {
		t.Fatal("failed directory delete during Create rollback must keep the room owned")
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(roomID), aliceID)
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover creator membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.removeMemberErr = nil
	left, err := r.Exit(ownerCtx, &ExitReq{RoomID: roomID})
	if err != nil || left == nil || left.Code == 200 {
		t.Fatalf("unbound leftover creator must not exit by roomId after failed Create: %+v err=%v", left, err)
	}
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(roomID), aliceID)
	if err != nil || !in {
		t.Fatalf("refused leftover exit must leave leftover membership in=%v err=%v", in, err)
	}
	if !r.owned.has(roomID) {
		t.Fatal("refused leftover exit must not reclaim the kept empty room")
	}
	look, err := r.Lookup(guestLookupCtx(t), &LookupReq{RoomID: roomID})
	if err != nil || look.Code != 200 {
		t.Fatalf("kept leftover room must still lookup after refused exit: %+v err=%v", look, err)
	}

	r.SetLocator(loc)
	retry, err := r.Enter(ownerCtx, &EnterReq{RoomID: roomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("creator retry enter after leftover failed Create: %+v err=%v", retry, err)
	}
	if ownerSess.Get(SessionInstRoomID) != roomID {
		t.Fatalf("successful enter must restore owner bind, got %v", ownerSess.Get(SessionInstRoomID))
	}
	okExit, err := r.Exit(ownerCtx, &ExitReq{RoomID: roomID})
	if err != nil || okExit.Code != 200 {
		t.Fatalf("successfully entered bound owner must still exit: %+v err=%v", okExit, err)
	}
	gone, err := r.Lookup(guestLookupCtx(t), &LookupReq{RoomID: roomID})
	if err != nil || gone.Code != 404 {
		t.Fatalf("bound owner exit of empty room must reclaim: %+v err=%v", gone, err)
	}
}

func TestRecoveredBoundMemberCanExitWithoutUIDRoom(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r1 := New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r1.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := boundStub(t, bobID)
	if ent, err := r1.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rid := r2.uidRoom[aliceID]; rid != "" {
		t.Fatalf("recover must not rebuild uidRoom, got %q", rid)
	}
	if rid := r2.uidRoom[bobID]; rid != "" {
		t.Fatalf("recover must not rebuild uidRoom, got %q", rid)
	}
	if ownerSess.Get(SessionInstRoomID) != created.RoomID || bobSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("frontend sessions should still bind the room owner=%v bob=%v", ownerSess.Get(SessionInstRoomID), bobSess.Get(SessionInstRoomID))
	}

	left, err := r2.Exit(bobCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || left.Code != 200 {
		t.Fatalf("bound member must still exit after recover without uidRoom: %+v err=%v", left, err)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || in {
		t.Fatalf("recovered bound exit must remove membership in=%v err=%v", in, err)
	}
	if bobSess.Get(SessionInstRoomID) != "" {
		t.Fatalf("recovered bound exit must clear session bind, got %v", bobSess.Get(SessionInstRoomID))
	}

	omitted, err := r2.Exit(ownerCtx, &ExitReq{})
	if err != nil || omitted.Code != 200 {
		t.Fatalf("bound owner omitting roomId must still exit after recover: %+v err=%v", omitted, err)
	}
	gone, err := r2.Lookup(guestLookupCtx(t), &LookupReq{RoomID: created.RoomID})
	if err != nil || gone.Code != 404 {
		t.Fatalf("last recovered bound exit must reclaim empty room: %+v err=%v", gone, err)
	}
}
