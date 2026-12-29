package room

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

var errPush = errors.New("push session failed")

// connectorSession 模拟 connector 上的前端会话数据。
type connectorSession struct {
	uid   string
	front map[string]interface{}
	calls int
	// fail 返回非 nil 时本次 PushToFront 失败；apply 为 true 表示 connector 已写入但响应丢失。
	fail   func(call int) (err error, apply bool)
	onKick func(ctx context.Context, s session.Session)
}

func newConnectorSession(t *testing.T, uid string) *connectorSession {
	t.Helper()
	useDefaultRoomPlayers(t)
	return &connectorSession{uid: uid, front: map[string]interface{}{}}
}

func (c *connectorSession) failAll() {
	c.fail = func(int) (error, bool) { return errPush, false }
}

func (c *connectorSession) failCall(n int, apply bool) {
	c.calls = 0
	c.fail = func(call int) (error, bool) {
		if call == n {
			return errPush, apply
		}
		return nil, false
	}
}

func (c *connectorSession) heal() { c.fail = nil }

func (c *connectorSession) get(key string) string {
	v, _ := c.front[key].(string)
	return v
}

// request 返回本次请求在 room backend 上的会话快照。
func (c *connectorSession) request() (context.Context, *clusterSession) {
	s := &clusterSession{stubSession: &stubSession{uid: c.uid, data: maps.Clone(c.front)}, conn: c}
	return context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(s)), s
}

type clusterSession struct {
	*stubSession
	conn *connectorSession
}

func (s *clusterSession) GetIsFrontend() bool { return false }

func (s *clusterSession) OnClose(func()) error { return constants.ErrOnCloseBackend }

func (s *clusterSession) PushToFront(context.Context) error {
	c := s.conn
	c.calls++
	snap := maps.Clone(s.data)
	if c.fail != nil {
		if err, apply := c.fail(c.calls); err != nil {
			if apply {
				c.front = snap
			}
			return err
		}
	}
	c.front = snap
	return nil
}

func (s *clusterSession) Kick(ctx context.Context) error {
	if s.conn.onKick != nil {
		s.conn.onKick(ctx, s)
	}
	return nil
}

func inGroup(app *fakeApp, roomID, uid string) bool {
	in, _ := app.GroupContainsMember(context.Background(), InstanceGroup(roomID), uid)
	return in
}

func clusterCreate(t *testing.T, r *Room, c *connectorSession) string {
	t.Helper()
	ctx, _ := c.request()
	roomID := mustCreateRoom(t, r, ctx)
	if got := c.get(SessionInstRoomID); got != roomID {
		t.Fatalf("create should push bind %q, got %q", roomID, got)
	}
	return roomID
}

func clusterEnter(t *testing.T, r *Room, c *connectorSession, roomID string) {
	t.Helper()
	ctx, _ := c.request()
	mustEnterRoom(t, r, ctx, roomID)
	if got := c.get(SessionInstRoomID); got != roomID {
		t.Fatalf("enter should push bind %q, got %q", roomID, got)
	}
}

func TestMonolithFrontSessionPushIsNoop(t *testing.T) {
	pool := session.NewSessionPool()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	ownerCtx, owner := poolBound(t, pool, aliceID)
	if err := owner.PushToFront(ownerCtx); !errors.Is(err, constants.ErrFrontSessionCantPushToFront) {
		t.Fatalf("frontend session should return ErrFrontSessionCantPushToFront, got %v", err)
	}
	_ = owner.Set(SessionInstLeaveRoomID, "gone-room")
	roomID := mustCreateRoom(t, r, ownerCtx)
	if got := sessionInstLeaveRoomID(owner); got != "" {
		t.Fatalf("stale leave marker should be cleared, got %q", got)
	}

	bobCtx, bob := poolBound(t, pool, bobID)
	_ = bob.Set(SessionInstRoomID, "gone-room")
	mustEnterRoom(t, r, bobCtx, roomID)
	mustExitRoom(t, r, bobCtx, roomID)
	if got := sessionInstRoomID(bob); got != "" {
		t.Fatalf("exit should clear bind, got %q", got)
	}

	app.membersErr = errors.New("members failed")
	app.membersFailIfPresent = carolID
	carolCtx, carol := poolBound(t, pool, carolID)
	if _, err := r.Enter(carolCtx, &EnterReq{RoomID: roomID}); err != app.membersErr {
		t.Fatalf("rollback on frontend session should return only the members error, got %v", err)
	}
	if got := sessionInstRoomID(carol); got != "" {
		t.Fatalf("rollback should clear bind, got %q", got)
	}
	app.membersErr = nil
	mustExitRoom(t, r, ownerCtx, roomID)
}

func TestCreatePushFailureRollsBack(t *testing.T) {
	for _, apply := range []bool{false, true} {
		app := newFakeApp("room-10")
		r := New(app, "connector", nil)
		alice := newConnectorSession(t, aliceID)
		alice.failCall(1, apply)
		ctx, s := alice.request()
		created, err := r.Create(ctx, &CreateReq{})
		if !errors.Is(err, errPush) {
			t.Fatalf("apply=%v: create should fail on push error: %+v err=%v", apply, created, err)
		}
		requireUnbound(t, r, s.stubSession)
		if got := alice.get(SessionInstRoomID); got != "" {
			t.Fatalf("apply=%v: connector bind should be rolled back, got %q", apply, got)
		}
		if n := r.owned.len(); n != 0 {
			t.Fatalf("apply=%v: created room should be rolled back, owned=%d", apply, n)
		}
		if n := len(app.groups); n != 0 {
			t.Fatalf("apply=%v: group should be rolled back, groups=%d", apply, n)
		}
		items, _ := r.loc.List(context.Background())
		if len(items) != 0 {
			t.Fatalf("apply=%v: directory should be rolled back, items=%v", apply, items)
		}
	}
}

func TestEnterPushFailureRollsBack(t *testing.T) {
	for _, apply := range []bool{false, true} {
		app := newFakeApp("room-10")
		r := New(app, "connector", nil)
		roomID := clusterCreate(t, r, newConnectorSession(t, aliceID))
		bob := newConnectorSession(t, bobID)
		bob.failCall(1, apply)
		ctx, s := bob.request()
		ent, err := r.Enter(ctx, &EnterReq{RoomID: roomID})
		if !errors.Is(err, errPush) {
			t.Fatalf("apply=%v: enter should fail on push error: %+v err=%v", apply, ent, err)
		}
		requireUnbound(t, r, s.stubSession)
		if got := bob.get(SessionInstRoomID); got != "" {
			t.Fatalf("apply=%v: connector bind should be rolled back, got %q", apply, got)
		}
		if inGroup(app, roomID, bobID) {
			t.Fatalf("apply=%v: new membership should be rolled back", apply)
		}
		if !inGroup(app, roomID, aliceID) || !r.owned.has(roomID) {
			t.Fatalf("apply=%v: room and owner should stay", apply)
		}
		if n := app.broadcastCount("onNewUser"); n != 0 {
			t.Fatalf("apply=%v: failed enter should not broadcast, got %d", apply, n)
		}
	}
}

func TestReenterPushFailureKeepsExistingBind(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	alice := newConnectorSession(t, aliceID)
	roomID := clusterCreate(t, r, alice)
	alice.failAll()
	ctx, _ := alice.request()
	if ent, err := r.Enter(ctx, &EnterReq{RoomID: roomID}); !errors.Is(err, errPush) {
		t.Fatalf("re-enter should fail on push error: %+v err=%v", ent, err)
	}
	if !inGroup(app, roomID, aliceID) || r.uidRoom[aliceID] != roomID {
		t.Fatal("existing membership should stay")
	}
	alice.heal()
	ctx, _ = alice.request()
	r.Say(ctx, &SayReq{RoomID: roomID, Content: "hi"})
	if n := app.broadcastCount("onMessage"); n != 1 {
		t.Fatalf("existing member should still say, got %d", n)
	}
}

func TestExitPushFailureIsReturned(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	roomID := clusterCreate(t, r, newConnectorSession(t, aliceID))
	bob := newConnectorSession(t, bobID)
	clusterEnter(t, r, bob, roomID)

	bob.failAll()
	ctx, _ := bob.request()
	if ex, err := r.Exit(ctx, &ExitReq{RoomID: roomID}); !errors.Is(err, errPush) {
		t.Fatalf("exit should fail on push error: %+v err=%v", ex, err)
	}
	if inGroup(app, roomID, bobID) {
		t.Fatal("membership should already be removed")
	}
	ctx, _ = bob.request()
	if ex, err := r.Exit(ctx, &ExitReq{RoomID: roomID}); !errors.Is(err, errPush) {
		t.Fatalf("idempotent exit should fail on push error: %+v err=%v", ex, err)
	}
	bob.heal()
	ctx, _ = bob.request()
	mustExitRoom(t, r, ctx, roomID)
	if got := bob.get(SessionInstRoomID); got != "" {
		t.Fatalf("retried exit should clear connector bind, got %q", got)
	}
}

func TestExitPushFailureKeepsEmptyRoomForRetry(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	alice := newConnectorSession(t, aliceID)
	roomID := clusterCreate(t, r, alice)
	alice.failAll()
	ctx, _ := alice.request()
	if ex, err := r.Exit(ctx, &ExitReq{RoomID: roomID}); !errors.Is(err, errPush) {
		t.Fatalf("exit should fail on push error: %+v err=%v", ex, err)
	}
	alice.heal()
	ctx, _ = alice.request()
	mustExitRoom(t, r, ctx, roomID)
	if got := alice.get(SessionInstRoomID); got != "" {
		t.Fatalf("retried exit should clear connector bind, got %q", got)
	}
	if r.owned.has(roomID) {
		t.Fatal("retried exit should reclaim the empty room")
	}
}

func TestForgetIfLeftPushFailureAborts(t *testing.T) {
	for _, op := range []string{"create", "enter"} {
		t.Run(op, func(t *testing.T) {
			app := newFakeApp("room-10")
			r := New(app, "connector", nil)
			roomID := clusterCreate(t, r, newConnectorSession(t, aliceID))
			bob := newConnectorSession(t, bobID)
			bob.front[SessionInstRoomID] = "gone-room"
			bob.front[SessionInstServerID] = "room-10"
			bob.failCall(1, false)
			ctx, s := bob.request()
			var err error
			if op == "create" {
				_, err = r.Create(ctx, &CreateReq{})
			} else {
				_, err = r.Enter(ctx, &EnterReq{RoomID: roomID})
			}
			if !errors.Is(err, errPush) {
				t.Fatalf("%s should fail when clearing stale bind fails, err=%v", op, err)
			}
			if got := sessionInstRoomID(s); got != "gone-room" {
				t.Fatalf("snapshot should keep the stale bind, got %q", got)
			}
			if r.owned.len() != 1 || inGroup(app, roomID, bobID) || r.uidRoom[bobID] != "" {
				t.Fatalf("%s should stop before joining", op)
			}
		})
	}
}

func TestReconcileLeaveMarkerPushFailureRollsBack(t *testing.T) {
	for _, op := range []string{"create", "enter"} {
		t.Run(op, func(t *testing.T) {
			app := newFakeApp("room-10")
			r := New(app, "connector", nil)
			roomID := clusterCreate(t, r, newConnectorSession(t, aliceID))
			bob := newConnectorSession(t, bobID)
			bob.front[SessionInstLeaveRoomID] = "gone-room"
			bob.failCall(2, false)
			ctx, s := bob.request()
			var err error
			if op == "create" {
				_, err = r.Create(ctx, &CreateReq{})
			} else {
				_, err = r.Enter(ctx, &EnterReq{RoomID: roomID})
			}
			if !errors.Is(err, errPush) {
				t.Fatalf("%s should fail when clearing leave marker fails, err=%v", op, err)
			}
			requireUnbound(t, r, s.stubSession)
			if got := bob.get(SessionInstRoomID); got != "" {
				t.Fatalf("connector bind should be rolled back, got %q", got)
			}
			if got := bob.get(SessionInstLeaveRoomID); got != "gone-room" {
				t.Fatalf("leave marker should be kept after rollback, got %q", got)
			}
			if r.owned.len() != 1 || inGroup(app, roomID, bobID) {
				t.Fatalf("%s should roll back the new membership", op)
			}
		})
	}
}

// staleLeftover 让 bob 的 Enter 在绑定推送成功后回滚，且退组与解绑推送都失败。
func staleLeftover(t *testing.T, app *fakeApp, r *Room, bob *connectorSession, roomID string) {
	t.Helper()
	app.membersErr = errors.New("members failed")
	app.membersFailIfPresent = bob.uid
	app.removeMemberErr = errors.New("remove failed")
	bob.failCall(2, false)
	ctx, _ := bob.request()
	_, err := r.Enter(ctx, &EnterReq{RoomID: roomID})
	if !errors.Is(err, app.membersErr) || !errors.Is(err, errPush) {
		t.Fatalf("enter should return members and unbind push errors, got %v", err)
	}
	app.membersErr, app.membersFailIfPresent, app.removeMemberErr = nil, "", nil
	bob.heal()
	if !inGroup(app, roomID, bob.uid) || bob.get(SessionInstRoomID) != roomID {
		t.Fatalf("setup should leave a leftover member with a stale connector bind")
	}
}

func requireStaleBindRejected(t *testing.T, app *fakeApp, r *Room, c *connectorSession, roomID string) {
	t.Helper()
	before := app.broadcastCount("onMessage")
	ctx, _ := c.request()
	r.Say(ctx, &SayReq{RoomID: roomID, Content: "hi"})
	if app.broadcastCount("onMessage") != before {
		t.Fatal("stale connector bind must not authorize say")
	}
	ctx, _ = c.request()
	if ex, err := r.Exit(ctx, &ExitReq{RoomID: roomID}); err != nil || ex.Code != 403 {
		t.Fatalf("stale connector bind must not authorize exit: %+v err=%v", ex, err)
	}
	ctx, _ = c.request()
	if k, err := r.Kick(ctx, &KickReq{RoomID: roomID, UID: "someone"}); err != nil || k.Code != 403 || k.Result != "not in room" {
		t.Fatalf("stale connector bind must not authorize kick: %+v err=%v", k, err)
	}
	if !inGroup(app, roomID, c.uid) {
		t.Fatal("rejected exit must not remove the leftover member")
	}
}

func TestUnbindPushFailureRevokesStaleBind(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	roomID := clusterCreate(t, r, newConnectorSession(t, aliceID))
	bob := newConnectorSession(t, bobID)
	staleLeftover(t, app, r, bob, roomID)
	requireStaleBindRejected(t, app, r, bob, roomID)

	// 重进再次失败时不得把陈旧绑定当作已有绑定保留。
	app.removeMemberErr = errors.New("remove failed")
	bob.failAll()
	ctx, s := bob.request()
	if _, err := r.Enter(ctx, &EnterReq{RoomID: roomID}); !errors.Is(err, errPush) {
		t.Fatalf("retry should fail, err=%v", err)
	}
	requireUnbound(t, r, s.stubSession)
	app.removeMemberErr = nil
	bob.heal()
	requireStaleBindRejected(t, app, r, bob, roomID)

	clusterEnter(t, r, bob, roomID)
	ctx, _ = bob.request()
	r.Say(ctx, &SayReq{RoomID: roomID, Content: "hi"})
	if n := app.broadcastCount("onMessage"); n != 1 {
		t.Fatalf("successful re-enter should restore say, got %d", n)
	}
	ctx, _ = bob.request()
	mustExitRoom(t, r, ctx, roomID)
}

type keepDirectoryLocator struct{ *MemoryLocator }

func (keepDirectoryLocator) Delete(context.Context, string) error {
	return errors.New("directory delete failed")
}

func TestCreateUnbindPushFailureRevokesOwnerBind(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	loc := NewMemoryLocator()
	r.SetLocator(keepDirectoryLocator{loc})
	alice := newConnectorSession(t, aliceID)
	app.membersErr = errors.New("members failed")
	app.removeMemberErr = errors.New("remove failed")
	alice.failCall(2, false)
	ctx, _ := alice.request()
	if _, err := r.Create(ctx, &CreateReq{}); !errors.Is(err, app.membersErr) || !errors.Is(err, errPush) {
		t.Fatalf("create should return members and unbind push errors, got %v", err)
	}
	app.membersErr, app.removeMemberErr = nil, nil
	alice.heal()
	roomID := alice.get(SessionInstRoomID)
	if roomID == "" || !r.owned.has(roomID) {
		t.Fatalf("setup should keep the room and a stale bind, got %q", roomID)
	}
	requireStaleBindRejected(t, app, r, alice, roomID)

	// owner 重启后续租与恢复都不得丢掉撤销记录。
	if err := r.KeepLocatorAlive(context.Background()); err != nil {
		t.Fatal(err)
	}
	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	requireStaleBindRejected(t, app, r2, alice, roomID)
	clusterEnter(t, r2, alice, roomID)
	ctx, _ = alice.request()
	mustExitRoom(t, r2, ctx, roomID)
}

// emptyRoom 创建房间后让房主断线，留下一间空房。
func emptyRoom(t *testing.T, app *fakeApp, r *Room) string {
	t.Helper()
	alice := newConnectorSession(t, aliceID)
	roomID := clusterCreate(t, r, alice)
	_, s := alice.request()
	removeFrontendSessionGroups(app, s)
	return roomID
}

func requireExitKeepsRoom(t *testing.T, r *Room, c *connectorSession, roomID string) {
	t.Helper()
	ctx, _ := c.request()
	mustExitRoom(t, r, ctx, roomID)
	if got := c.get(SessionInstRoomID); got != "" {
		t.Fatalf("exit should clear the stale connector bind, got %q", got)
	}
	if !r.owned.has(roomID) {
		t.Fatal("exit without a prior real Exit must not reclaim the empty room")
	}
	if _, found, err := r.loc.Lookup(context.Background(), roomID); err != nil || !found {
		t.Fatalf("directory entry should stay, found=%v err=%v", found, err)
	}
}

func TestExitAfterFailedJoinDoesNotReclaimEmptyRoom(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := "same owner"
		if restart {
			name = "after recovery"
		}
		t.Run(name, func(t *testing.T) {
			app := newFakeApp("room-10")
			r := New(app, "connector", nil)
			roomID := emptyRoom(t, app, r)
			bob := newConnectorSession(t, bobID)
			app.membersErr = errors.New("members failed")
			app.membersFailIfPresent = bobID
			bob.failCall(2, false)
			ctx, _ := bob.request()
			if _, err := r.Enter(ctx, &EnterReq{RoomID: roomID}); !errors.Is(err, errPush) {
				t.Fatalf("enter should fail, err=%v", err)
			}
			app.membersErr, app.membersFailIfPresent = nil, ""
			bob.heal()
			if inGroup(app, roomID, bobID) || bob.get(SessionInstRoomID) != roomID {
				t.Fatal("setup should leave a removed member with a stale connector bind")
			}
			if restart {
				r = recoverRoom(t, app, r)
			}
			requireExitKeepsRoom(t, r, bob, roomID)
		})
	}
}

func recoverRoom(t *testing.T, app *fakeApp, r *Room) *Room {
	t.Helper()
	if err := r.KeepLocatorAlive(context.Background()); err != nil {
		t.Fatal(err)
	}
	next := New(app, "connector", nil)
	next.SetLocator(r.loc)
	if err := next.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	return next
}

func TestExitAfterOtherFailedUnbindDoesNotReclaimEmptyRoom(t *testing.T) {
	cases := map[string]func(r *Room, ctx context.Context, roomID string) error{
		"forgetIfLeft": func(r *Room, ctx context.Context, _ string) error {
			_, err := r.Create(ctx, &CreateReq{})
			return err
		},
		"idempotent exit": func(r *Room, ctx context.Context, roomID string) error {
			_, err := r.Exit(ctx, &ExitReq{RoomID: roomID})
			return err
		},
	}
	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			app := newFakeApp("room-10")
			r := New(app, "connector", nil)
			roomID := emptyRoom(t, app, r)
			bob := newConnectorSession(t, bobID)
			bob.front[SessionInstRoomID] = roomID
			bob.failAll()
			ctx, _ := bob.request()
			if err := op(r, ctx, roomID); !errors.Is(err, errPush) {
				t.Fatalf("setup should fail on push, err=%v", err)
			}
			bob.heal()
			requireExitKeepsRoom(t, recoverRoom(t, app, r), bob, roomID)
		})
	}
}

func TestDeferredExitReclaimSurvivesRecovery(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	alice := newConnectorSession(t, aliceID)
	roomID := clusterCreate(t, r, alice)
	alice.failAll()
	for i := 0; i < 2; i++ {
		ctx, _ := alice.request()
		if _, err := r.Exit(ctx, &ExitReq{RoomID: roomID}); !errors.Is(err, errPush) {
			t.Fatalf("exit #%d should fail on push, err=%v", i+1, err)
		}
	}
	alice.heal()
	next := recoverRoom(t, app, r)
	ctx, _ := alice.request()
	mustExitRoom(t, next, ctx, roomID)
	if next.owned.has(roomID) {
		t.Fatal("retried real Exit should reclaim the empty room after recovery")
	}
}
