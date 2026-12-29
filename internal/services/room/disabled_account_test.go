package room

import (
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func TestLeftoverMemberRoutesRejectDisabledAccount(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, aliceID, bobID)

	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, _ := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)

	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", bobID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if resp, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID}); err != nil || resp.Code != 403 {
		t.Fatalf("disabled leftover enter: %+v err=%v", resp, err)
	}
	before := a.broadcastCount("onMessage")
	r.Say(bobCtx, &SayReq{RoomID: roomID, Content: "nope"})
	if got := a.broadcastCount("onMessage"); got != before {
		t.Fatalf("disabled leftover say must not broadcast, got %d want %d", got, before)
	}
}

func TestSessionPushRoutesRejectDisabledAccount(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, aliceID, bobID)

	r := New(newFakeApp("room-10"), "connector", nil)
	roomID := clusterCreate(t, r, newConnectorSession(t, aliceID))
	bob := newConnectorSession(t, bobID)
	clusterEnter(t, r, bob, roomID)

	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", bobID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	ctx, _ := bob.request()
	if left, err := r.Exit(ctx, &ExitReq{RoomID: roomID}); err != nil || left.Code != 403 {
		t.Fatalf("disabled exit: %+v err=%v", left, err)
	}
}

func TestLeaseCreateRejectsDisabledOwner(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, aliceID)

	loc := NewMemoryLocator()
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(loc)
	ownerCtx, _ := boundStub(t, aliceID)
	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", aliceID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	resp, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || resp.Code != 403 {
		t.Fatalf("disabled create: %+v err=%v", resp, err)
	}
}