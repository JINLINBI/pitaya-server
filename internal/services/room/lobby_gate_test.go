package room

import (
	"context"
	"errors"
	"testing"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// 用字面量，便于在引入该会话键之前的版本上运行这些回归测试。
const lobbyJoinedKey = "lobby_joined"

type lobbyRealApp struct {
	*realGroupsApp
	broadcasts map[string]int
}

func newLobbyRealApp(t *testing.T) *lobbyRealApp {
	return &lobbyRealApp{realGroupsApp: newRealGroupsApp(t), broadcasts: map[string]int{}}
}

func (a *lobbyRealApp) GroupBroadcast(_ context.Context, _, _, route string, _ interface{}) error {
	a.broadcasts[route]++
	return nil
}

// setupLobbyLeftover 让 Join 在入组后读取成员失败且回滚退组也失败。
func setupLobbyLeftover(t *testing.T) (*lobbyRealApp, *Room, context.Context, *stubSession) {
	t.Helper()
	app := newLobbyRealApp(t)
	r := New(app, "connector", nil)
	r.Init()
	ctx, sess := boundStub(t, aliceID)
	app.failMembersCall = 2
	app.removeMemberErr = errors.New("group remove failed")
	if joined, err := r.Join(ctx); !errors.Is(err, app.membersErr) {
		t.Fatalf("join should fail on second GroupMembers: %+v err=%v", joined, err)
	}
	app.requireMember(t, LobbyGroup, aliceID)
	app.removeMemberErr = nil
	return app, r, ctx, sess
}

func TestLeftoverLobbyMemberCannotMessage(t *testing.T) {
	app, r, ctx, _ := setupLobbyLeftover(t)
	r.Message(ctx, &UserMessage{Content: "leftover"})
	if n := app.broadcasts["onMessage"]; n != 0 {
		t.Fatalf("leftover lobby member should not broadcast, got %d", n)
	}
}

func TestLeftoverLobbyMemberRetryJoin(t *testing.T) {
	app, r, _, sess := setupLobbyLeftover(t)
	ctx, counted := countOnClose(sess)
	if joined, err := r.Join(ctx); err != nil || joined.Code != 200 {
		t.Fatalf("leftover retry join: %+v err=%v", joined, err)
	}
	if n := app.broadcasts["onNewUser"]; n != 1 {
		t.Fatalf("leftover retry should broadcast onNewUser, got %d", n)
	}
	if counted.onClose != 1 {
		t.Fatalf("leftover retry should register OnClose, got %d", counted.onClose)
	}
	r.Message(ctx, &UserMessage{Content: "joined"})
	if n := app.broadcasts["onMessage"]; n != 1 {
		t.Fatalf("joined member should broadcast, got %d", n)
	}

	if joined, err := r.Join(ctx); err != nil || joined.Code != 200 {
		t.Fatalf("repeated join: %+v err=%v", joined, err)
	}
	if counted.onClose != 1 || app.broadcasts["onNewUser"] != 1 {
		t.Fatalf("repeated join should stay idempotent: onClose=%d onNewUser=%d", counted.onClose, app.broadcasts["onNewUser"])
	}
}

func TestFailedLeftoverLobbyRetryStaysGated(t *testing.T) {
	app, r, ctx, _ := setupLobbyLeftover(t)
	app.failMembersCall = 2
	app.removeMemberErr = errors.New("group remove failed")
	if joined, err := r.Join(ctx); !errors.Is(err, app.membersErr) {
		t.Fatalf("leftover retry should fail on second GroupMembers: %+v err=%v", joined, err)
	}
	app.requireMember(t, LobbyGroup, aliceID)
	r.Message(ctx, &UserMessage{Content: "still leftover"})
	if n := app.broadcasts["onMessage"]; n != 0 {
		t.Fatalf("failed leftover retry should not allow broadcast, got %d", n)
	}

	app.removeMemberErr = nil
	app.failMembersCall = 2
	if joined, err := r.Join(ctx); !errors.Is(err, app.membersErr) {
		t.Fatalf("leftover retry should fail on second GroupMembers: %+v err=%v", joined, err)
	}
	if in, err := app.GroupContainsMember(ctx, LobbyGroup, aliceID); err != nil || in {
		t.Fatalf("failed leftover retry should roll back membership: in=%v err=%v", in, err)
	}
}

func inLobby(app *fakeApp, uid string) bool {
	in, _ := app.GroupContainsMember(context.Background(), LobbyGroup, uid)
	return in
}

func TestLobbyJoinPushesMarkerToConnector(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()
	other := New(app, "connector", nil)

	alice := newConnectorSession(t, aliceID)
	ctx, _ := alice.request()
	if joined, err := r.Join(ctx); err != nil || joined.Code != 200 {
		t.Fatalf("join: %+v err=%v", joined, err)
	}
	if got := alice.get(lobbyJoinedKey); got != aliceID {
		t.Fatalf("join should push lobby marker to connector, got %q", got)
	}
	ctx, _ = alice.request()
	other.Message(ctx, &UserMessage{Content: "across replicas"})
	if n := app.broadcastCount("onMessage"); n != 1 {
		t.Fatalf("other replica should accept joined session, got %d", n)
	}

	alice.failAll()
	ctx, _ = alice.request()
	if joined, err := other.Join(ctx); err != nil || joined.Code != 200 {
		t.Fatalf("repeated join should stay idempotent: %+v err=%v", joined, err)
	}
	if !inLobby(app, aliceID) || app.broadcastCount("onNewUser") != 1 {
		t.Fatalf("repeated join changed lobby state: onNewUser=%d", app.broadcastCount("onNewUser"))
	}
}

func TestLobbyJoinPushFailureRollsBack(t *testing.T) {
	for _, apply := range []bool{false, true} {
		app := newFakeApp("room-10")
		r := New(app, "connector", nil)
		r.Init()
		alice := newConnectorSession(t, aliceID)
		alice.failCall(1, apply)
		ctx, s := alice.request()
		if joined, err := r.Join(ctx); !errors.Is(err, errPush) {
			t.Fatalf("apply=%v: join should fail on push error: %+v err=%v", apply, joined, err)
		}
		if got := sessionString(s, lobbyJoinedKey); got != "" {
			t.Fatalf("apply=%v: local lobby marker should be rolled back, got %q", apply, got)
		}
		if got := alice.get(lobbyJoinedKey); got != "" {
			t.Fatalf("apply=%v: connector lobby marker should be rolled back, got %q", apply, got)
		}
		if inLobby(app, aliceID) {
			t.Fatalf("apply=%v: lobby membership should be rolled back", apply)
		}
		if n := app.broadcastCount("onNewUser"); n != 0 {
			t.Fatalf("apply=%v: failed join should not broadcast onNewUser, got %d", apply, n)
		}

		alice.heal()
		ctx, _ = alice.request()
		if joined, err := r.Join(ctx); err != nil || joined.Code != 200 {
			t.Fatalf("apply=%v: retry join: %+v err=%v", apply, joined, err)
		}
		if n := app.broadcastCount("onNewUser"); n != 1 {
			t.Fatalf("apply=%v: retry should broadcast onNewUser, got %d", apply, n)
		}
	}
}

func TestLobbyJoinIncompleteRollbackKicksWhenStillInGroup(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()
	alice := newConnectorSession(t, aliceID)
	kicked := false
	alice.onKick = func(_ context.Context, s session.Session) {
		kicked = true
		app.removeMemberErr = nil
		removeFrontendSessionGroups(app, s)
		alice.front[lobbyJoinedKey] = ""
	}
	alice.fail = func(call int) (error, bool) {
		if call == 1 {
			return errPush, true // join marker applied on connector, then error
		}
		if call == 2 {
			return errPush, false // rollback marker clear fails
		}
		return nil, false
	}
	app.removeMemberErr = errors.New("group remove failed")
	ctx, _ := alice.request()
	if joined, err := r.Join(ctx); err == nil {
		t.Fatalf("join should fail: %+v", joined)
	}
	if !kicked {
		t.Fatal("incomplete rollback should kick session still in lobby group")
	}
	if inLobby(app, aliceID) {
		t.Fatal("kicked session should leave lobby group")
	}
	ctx, _ = alice.request()
	r.Message(ctx, &UserMessage{Content: "must not send"})
	if n := app.broadcastCount("onMessage"); n != 0 {
		t.Fatalf("after kick must not broadcast, got %d", n)
	}
}

func TestLobbyJoinPushFailureLeftoverCannotMessage(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()
	alice := newConnectorSession(t, aliceID)
	alice.failAll()
	app.removeMemberErr = errors.New("group remove failed")
	ctx, _ := alice.request()
	if joined, err := r.Join(ctx); !errors.Is(err, errPush) {
		t.Fatalf("join should fail on push error: %+v err=%v", joined, err)
	}
	if !inLobby(app, aliceID) {
		t.Fatal("expected leftover lobby member")
	}
	ctx, _ = alice.request()
	r.Message(ctx, &UserMessage{Content: "leftover"})
	if n := app.broadcastCount("onMessage"); n != 0 {
		t.Fatalf("leftover lobby member should not broadcast, got %d", n)
	}

	app.removeMemberErr = nil
	alice.heal()
	ctx, _ = alice.request()
	if joined, err := r.Join(ctx); err != nil || joined.Code != 200 {
		t.Fatalf("leftover retry join: %+v err=%v", joined, err)
	}
	if n := app.broadcastCount("onNewUser"); n != 1 {
		t.Fatalf("leftover retry should broadcast onNewUser, got %d", n)
	}
}

func TestStaleLobbyMarkerClearedOnFailedJoin(t *testing.T) {
	app := &nthMembersFailApp{fakeApp: newFakeApp("room-10"), err: errors.New("group members failed")}
	r := New(app, "connector", nil)
	r.Init()
	alice := newConnectorSession(t, aliceID)
	alice.front[lobbyJoinedKey] = aliceID
	app.failOn = 2
	app.removeMemberErr = errors.New("group remove failed")
	ctx, _ := alice.request()
	if joined, err := r.Join(ctx); !errors.Is(err, app.err) {
		t.Fatalf("join should fail on second GroupMembers: %+v err=%v", joined, err)
	}
	if got := alice.get(lobbyJoinedKey); got != "" {
		t.Fatalf("stale lobby marker should be cleared, got %q", got)
	}
	ctx, _ = alice.request()
	r.Message(ctx, &UserMessage{Content: "stale"})
	if n := app.broadcastCount("onMessage"); n != 0 {
		t.Fatalf("stale marker should not allow broadcast, got %d", n)
	}
}

type onCloseCaptureSession struct {
	session.Session
	callbacks []func()
}

func (s *onCloseCaptureSession) OnClose(f func()) error {
	s.callbacks = append(s.callbacks, f)
	return s.Session.OnClose(f)
}

func (s *onCloseCaptureSession) disconnect() {
	for _, f := range s.callbacks {
		f()
	}
}

func captureOnClose(s session.Session) (context.Context, *onCloseCaptureSession) {
	c := &onCloseCaptureSession{Session: s}
	return context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(c)), c
}

func TestLobbyDisconnectCleanupWithGate(t *testing.T) {
	pool := session.NewSessionPool()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()

	_, front := poolBound(t, pool, aliceID)
	ctx, s := captureOnClose(front)
	if joined, err := r.Join(ctx); err != nil || joined.Code != 200 {
		t.Fatalf("monolith join: %+v err=%v", joined, err)
	}
	if got := sessionString(s, lobbyJoinedKey); got != aliceID {
		t.Fatalf("monolith join should record lobby marker, got %q", got)
	}
	s.disconnect()
	if inLobby(app, aliceID) {
		t.Fatal("monolith disconnect should remove lobby member")
	}

	leftoverApp := newLobbyRealApp(t)
	leftoverRoom := New(leftoverApp, "connector", nil)
	leftoverRoom.Init()
	_, stub := boundStub(t, aliceID)
	leftoverCtx, leftover := captureOnClose(stub)
	leftoverApp.failMembersCall = 2
	leftoverApp.removeMemberErr = errors.New("group remove failed")
	if _, err := leftoverRoom.Join(leftoverCtx); !errors.Is(err, leftoverApp.membersErr) {
		t.Fatalf("join should fail on second GroupMembers: err=%v", err)
	}
	leftoverApp.requireMember(t, LobbyGroup, aliceID)
	leftoverApp.removeMemberErr = nil
	leftover.disconnect()
	if in, err := leftoverApp.GroupContainsMember(context.Background(), LobbyGroup, aliceID); err != nil || in {
		t.Fatalf("OnClose should remove leftover lobby member: in=%v err=%v", in, err)
	}

	hookApp, _, _, hookLeftover := setupLobbyLeftover(t)
	removeFrontendSessionGroups(hookApp, hookLeftover)
	if in, err := hookApp.GroupContainsMember(context.Background(), LobbyGroup, aliceID); err != nil || in {
		t.Fatalf("disconnect hook should remove leftover lobby member: in=%v err=%v", in, err)
	}

	bob := newConnectorSession(t, bobID)
	bobCtx, _ := bob.request()
	if joined, err := r.Join(bobCtx); err != nil || joined.Code != 200 {
		t.Fatalf("cluster join: %+v err=%v", joined, err)
	}
	removeFrontendSessionGroups(app, &stubSession{uid: bobID, data: bob.front})
	if inLobby(app, bobID) {
		t.Fatal("connector disconnect should remove lobby member")
	}
}
