package room

import (
	"context"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
)

const (
	aliceID = "1"
	bobID   = "2"
)

func TestLobbyJoinMessageRequiresBind(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()

	unauth, err := r.Join(handlertest.Unbound())
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound join: %+v err=%v", unauth, err)
	}
	missing, err := r.Join(context.Background())
	if err != nil || missing.Code != 401 {
		t.Fatalf("missing session join: %+v err=%v", missing, err)
	}

	r.Message(handlertest.Unbound(), &UserMessage{Content: "should drop"})
	if app.broadcastCount("onMessage") != 0 {
		t.Fatalf("unbound message should not broadcast, got %d", app.broadcastCount("onMessage"))
	}

	handlertest.UseMemoryAccounts(t, aliceID)
	ctx, sess := boundStub(aliceID)
	if err := sess.Set("username", "Alice"); err != nil {
		t.Fatal(err)
	}
	joined, err := r.Join(ctx)
	if err != nil || joined.Code != 200 {
		t.Fatalf("join: %+v err=%v", joined, err)
	}
	members, err := app.GroupMembers(ctx, LobbyGroup)
	if err != nil || len(members) != 1 || members[0] != aliceID {
		t.Fatalf("lobby members: %v err=%v", members, err)
	}

	r.Message(ctx, &UserMessage{Name: "spoof", Content: "hello"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("bound message broadcasts=%d", app.broadcastCount("onMessage"))
	}
}

func TestLobbyMessageRejectsUnbound(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()

	r.Message(handlertest.Unbound(), &UserMessage{Content: "should drop"})
	if app.broadcastCount("onMessage") != 0 {
		t.Fatalf("unbound message should not broadcast, got %d", app.broadcastCount("onMessage"))
	}
	r.Message(context.Background(), &UserMessage{Content: "no session"})
	if app.broadcastCount("onMessage") != 0 {
		t.Fatalf("missing session should not broadcast, got %d", app.broadcastCount("onMessage"))
	}
}

func TestLobbyMessageRejectsBoundNotJoined(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()

	handlertest.UseMemoryAccounts(t, aliceID)
	ctx, _ := boundStub(aliceID)
	r.Message(ctx, &UserMessage{Name: "spoof", Content: "not in lobby"})
	if app.broadcastCount("onMessage") != 0 {
		t.Fatalf("bound but not joined should not broadcast, got %d", app.broadcastCount("onMessage"))
	}
	in, err := app.GroupContainsMember(ctx, LobbyGroup, aliceID)
	if err != nil || in {
		t.Fatalf("message must not auto-join lobby in=%v err=%v", in, err)
	}
}

func TestLobbyMessageSucceedsWhenJoined(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()

	handlertest.UseMemoryAccounts(t, aliceID)
	ctx, sess := boundStub(aliceID)
	if err := sess.Set("username", "Alice"); err != nil {
		t.Fatal(err)
	}
	joined, err := r.Join(ctx)
	if err != nil || joined.Code != 200 {
		t.Fatalf("join: %+v err=%v", joined, err)
	}

	r.Message(ctx, &UserMessage{Name: "spoof", Content: "hello lobby"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("joined message broadcasts=%d", app.broadcastCount("onMessage"))
	}

	if err := app.GroupRemoveMember(ctx, LobbyGroup, aliceID); err != nil {
		t.Fatal(err)
	}
	r.Message(ctx, &UserMessage{Content: "after leave"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("left lobby should not broadcast, got %d", app.broadcastCount("onMessage"))
	}
}

func TestLobbyJoinGroupMembersFailDoesNotLeaveMember(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()

	handlertest.UseMemoryAccounts(t, aliceID)
	ctx, _ := boundStub(aliceID)
	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = aliceID
	joined, err := r.Join(ctx)
	if err == nil {
		t.Fatalf("join should fail when GroupMembers fails after add: %+v", joined)
	}
	in, err := app.GroupContainsMember(context.Background(), LobbyGroup, aliceID)
	if err != nil || in {
		t.Fatalf("failed Join must not leave the player in the lobby in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	retry, err := r.Join(ctx)
	if err != nil || retry.Code != 200 {
		t.Fatalf("retry join after failed Join: %+v err=%v", retry, err)
	}
	in, err = app.GroupContainsMember(context.Background(), LobbyGroup, aliceID)
	if err != nil || !in {
		t.Fatalf("successful retry must join lobby in=%v err=%v", in, err)
	}

	r.Message(ctx, &UserMessage{Content: "after retry"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("joined message broadcasts=%d", app.broadcastCount("onMessage"))
	}
}

// nthMembersFailApp 让第 failOn 次 GroupMembers 失败，用于触发入组后的成员列表读取错误。
type nthMembersFailApp struct {
	*fakeApp
	failOn int
	err    error
}

func (a *nthMembersFailApp) GroupMembers(ctx context.Context, groupName string) ([]string, error) {
	if a.failOn > 0 {
		a.failOn--
		if a.failOn == 0 {
			return nil, a.err
		}
	}
	return a.fakeApp.GroupMembers(ctx, groupName)
}

func TestLobbyJoinGroupMembersFailKeepsExistingMember(t *testing.T) {
	app := &nthMembersFailApp{fakeApp: newFakeApp("room-10"), err: errString("group members failed")}
	r := New(app, "connector", nil)
	r.Init()

	handlertest.UseMemoryAccounts(t, aliceID)
	ctx, _ := boundStub(aliceID)
	joined, err := r.Join(ctx)
	if err != nil || joined.Code != 200 {
		t.Fatalf("join: %+v err=%v", joined, err)
	}

	app.failOn = 2
	again, err := r.Join(ctx)
	if err != app.err {
		t.Fatalf("rejoin should fail when GroupMembers fails after add: %+v err=%v", again, err)
	}
	in, err := app.GroupContainsMember(context.Background(), LobbyGroup, aliceID)
	if err != nil || !in {
		t.Fatalf("failed rejoin must not remove an existing lobby member in=%v err=%v", in, err)
	}

	r.Message(ctx, &UserMessage{Content: "still in lobby"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("existing member should still broadcast, got %d", app.broadcastCount("onMessage"))
	}
}

func TestInstanceRoutesRequireBind(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	unbound := handlertest.Unbound()

	created, err := r.Create(unbound, &CreateReq{})
	if err != nil || created.Code != 401 {
		t.Fatalf("unbound create: %+v err=%v", created, err)
	}
	look, err := r.Lookup(unbound, &LookupReq{RoomID: "room-1"})
	if err != nil || look.Code != 401 {
		t.Fatalf("unbound lookup: %+v err=%v", look, err)
	}
	ent, err := r.Enter(unbound, &EnterReq{RoomID: "room-1"})
	if err != nil || ent.Code != 401 {
		t.Fatalf("unbound enter: %+v err=%v", ent, err)
	}
	ex, err := r.Exit(unbound, &ExitReq{RoomID: "room-1"})
	if err != nil || ex.Code != 401 {
		t.Fatalf("unbound exit: %+v err=%v", ex, err)
	}
	kick, err := r.Kick(unbound, &KickReq{RoomID: "room-1", UID: bobID})
	if err != nil || kick.Code != 401 {
		t.Fatalf("unbound kick: %+v err=%v", kick, err)
	}
}
