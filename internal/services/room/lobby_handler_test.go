package room

import (
	"context"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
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

	ctx, sess := boundStub("alice")
	if err := sess.Set("username", "Alice"); err != nil {
		t.Fatal(err)
	}
	joined, err := r.Join(ctx)
	if err != nil || joined.Code != 200 {
		t.Fatalf("join: %+v err=%v", joined, err)
	}
	members, err := app.GroupMembers(ctx, LobbyGroup)
	if err != nil || len(members) != 1 || members[0] != "alice" {
		t.Fatalf("lobby members: %v err=%v", members, err)
	}

	r.Message(ctx, &UserMessage{Name: "spoof", Content: "hello"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("bound message broadcasts=%d", app.broadcastCount("onMessage"))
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
	kick, err := r.Kick(unbound, &KickReq{RoomID: "room-1", UID: "bob"})
	if err != nil || kick.Code != 401 {
		t.Fatalf("unbound kick: %+v err=%v", kick, err)
	}
}
