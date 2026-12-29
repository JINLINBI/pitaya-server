package room

import (
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func TestRoomRoutesRecheckPlayerAccounts(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, aliceID, bobID)

	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.Init()
	pool := session.NewSessionPool()
	r.SetFrontendSessions(pool)

	ghostCtx, _ := poolBoundSession(t, pool, "99")
	if resp, err := r.Join(ghostCtx); err != nil || resp.Code != 401 || resp.Result != "account not found" {
		t.Fatalf("unknown player join: %+v err=%v", resp, err)
	}

	ownerCtx, _ := poolBoundSession(t, pool, aliceID)
	guestCtx, _ := poolBoundSession(t, pool, bobID)
	if resp, err := r.Join(guestCtx); err != nil || resp.Code != 200 {
		t.Fatalf("join: %+v err=%v", resp, err)
	}
	roomID := mustCreateRoom(t, r, ownerCtx)
	mustEnterRoom(t, r, guestCtx, roomID)
	r.Say(guestCtx, &SayReq{RoomID: roomID, Content: "hello"})
	if got := app.broadcastCount("onMessage"); got != 1 {
		t.Fatalf("say broadcasts=%d", got)
	}

	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", bobID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	r.Say(guestCtx, &SayReq{RoomID: roomID, Content: "dropped"})
	r.Message(guestCtx, &UserMessage{Content: "dropped"})
	if got := app.broadcastCount("onMessage"); got != 1 {
		t.Fatalf("disabled player must not broadcast, got %d", got)
	}
	if resp, err := r.Lookup(guestCtx, &LookupReq{RoomID: roomID}); err != nil || resp.Code != 403 {
		t.Fatalf("disabled lookup: %+v err=%v", resp, err)
	}
	if resp, err := r.Enter(guestCtx, &EnterReq{RoomID: roomID}); err != nil || resp.Code != 403 {
		t.Fatalf("disabled enter: %+v err=%v", resp, err)
	}
	if resp, err := r.Exit(guestCtx, &ExitReq{RoomID: roomID}); err != nil || resp.Code != 403 {
		t.Fatalf("disabled exit: %+v err=%v", resp, err)
	}
	if resp, err := r.Create(guestCtx, &CreateReq{}); err != nil || resp.Code != 403 {
		t.Fatalf("disabled create: %+v err=%v", resp, err)
	}
	if resp, err := r.Kick(guestCtx, &KickReq{RoomID: roomID, UID: aliceID}); err != nil || resp.Code != 403 || resp.Result != "account disabled" {
		t.Fatalf("disabled kick: %+v err=%v", resp, err)
	}
}
