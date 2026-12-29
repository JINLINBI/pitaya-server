package room

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

func TestParseLocatorValueLegacyAndJSON(t *testing.T) {
	t.Parallel()
	sid, owner := parseLocatorValue("room-10")
	if sid != "room-10" || owner != "" {
		t.Fatalf("legacy sid=%q owner=%q", sid, owner)
	}
	sid, owner = parseLocatorValue(`{"serverId":"room-11","owner":"1"}`)
	if sid != "room-11" || owner != aliceID {
		t.Fatalf("json sid=%q owner=%q", sid, owner)
	}
	sid, owner = parseLocatorValue("  ")
	if sid != "" || owner != "" {
		t.Fatalf("empty sid=%q owner=%q", sid, owner)
	}
}

func TestRecoverRebindsAfterOwnerRestart(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r1 := New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r1.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, _ := boundStub(t, bobID)
	if ent, err := r1.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	// 模拟 owner 进程重启：内存 registry 清空，etcd 目录与 Groups 仍在。
	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if r2.owned.has(created.RoomID) {
		t.Fatal("restarted process should start with empty registry")
	}

	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !r2.owned.has(created.RoomID) {
		t.Fatal("recover should rebind room onto this process")
	}
	if r2.owned.owner(created.RoomID) != aliceID {
		t.Fatalf("owner=%q", r2.owned.owner(created.RoomID))
	}

	look, err := r2.Lookup(guestLookupCtx(t), &LookupReq{RoomID: created.RoomID})
	if err != nil || look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("lookup after recover: %+v err=%v", look, err)
	}

	carolCtx, _ := boundStub(t, carolID)
	ent, err := r2.Enter(carolCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || ent.Code != 200 {
		t.Fatalf("enter after recover: %+v err=%v", ent, err)
	}

	kicked, err := r2.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err != nil || kicked.Code != 200 {
		t.Fatalf("kick after recover: %+v err=%v", kicked, err)
	}

	sid, owner, found, err := loc.GetOwned(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" || owner != aliceID {
		t.Fatalf("rebind catalog sid=%q owner=%q found=%v err=%v", sid, owner, found, err)
	}
}

func TestLazyRebindOnEnterAfterRestart(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r1 := New(app, "connector", nil)
	r1.SetLocator(loc)
	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r1.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	guestCtx, _ := boundStub(t, bobID)
	ent, err := r2.Enter(guestCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || ent.Code != 200 {
		t.Fatalf("lazy rebind enter: %+v err=%v", ent, err)
	}
	if !r2.owned.has(created.RoomID) || r2.owned.owner(created.RoomID) != aliceID {
		t.Fatalf("lazy rebind registry owner=%q", r2.owned.owner(created.RoomID))
	}
}

func TestRecoverCleansStaleLocatorKeys(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	loc.PutBinding(Binding{RoomID: "broken", ServerID: "", Owner: aliceID})
	if err := loc.PutOwned(context.Background(), "foreign", "room-11", daveID); err != nil {
		t.Fatal(err)
	}
	if err := loc.PutOwned(context.Background(), "mine", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}

	if err := r.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range items {
		if b.RoomID == "broken" {
			t.Fatal("broken key should be deleted from catalog")
		}
	}
	if _, found, err := loc.Lookup(context.Background(), "broken"); err != nil || found {
		t.Fatalf("broken key should be deleted found=%v err=%v", found, err)
	}
	sid, found, err := loc.Lookup(context.Background(), "foreign")
	if err != nil || !found || sid != "room-11" {
		t.Fatalf("foreign key should stay sid=%q found=%v err=%v", sid, found, err)
	}
	if r.owned.has("foreign") {
		t.Fatal("must not steal another server's room")
	}
	if !r.owned.has("mine") {
		t.Fatal("own room should be rebound")
	}

	guestCtx, _ := boundStub(t, erinID)
	miss, err := r.Enter(guestCtx, &EnterReq{RoomID: "foreign"})
	if err != nil || miss.Code != 404 {
		t.Fatalf("foreign enter: %+v err=%v", miss, err)
	}
}

func TestRecoverBadKeyDeleteErrorIsObserved(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r := New(app, "connector", nil)

	loc.PutBinding(Binding{RoomID: "broken", ServerID: "", Owner: aliceID})
	if err := loc.PutOwned(context.Background(), "foreign", "room-11", daveID); err != nil {
		t.Fatal(err)
	}
	if err := loc.PutOwned(context.Background(), "mine", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}

	failErr := errString("directory delete failed")
	r.SetLocator(&failingDeleteLocator{Locator: loc, err: failErr})

	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	if err := r.Recover(context.Background()); err != nil {
		t.Fatalf("one bad-key delete failure must not abort Recover of other rooms: %v", err)
	}
	if !strings.Contains(logs.String(), failErr.Error()) {
		t.Fatalf("recover must observe bad-key delete error, got %q", logs.String())
	}

	foundBroken := false
	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range items {
		if b.RoomID == "broken" {
			foundBroken = true
		}
	}
	if !foundBroken {
		t.Fatal("failed bad-key delete must not treat the key as gone")
	}
	if r.owned.has("broken") {
		t.Fatal("must not restore a bad directory key")
	}
	if !r.owned.has("mine") {
		t.Fatal("own valid room should still be rebound")
	}
	if r.owned.has("foreign") {
		t.Fatal("must not steal another server's room")
	}
	sid, found, err := loc.Lookup(context.Background(), "foreign")
	if err != nil || !found || sid != "room-11" {
		t.Fatalf("foreign key should stay sid=%q found=%v err=%v", sid, found, err)
	}
	sid, owner, found, err := loc.GetOwned(context.Background(), "mine")
	if err != nil || !found || sid != "room-10" || owner != aliceID {
		t.Fatalf("own room rebind catalog sid=%q owner=%q found=%v err=%v", sid, owner, found, err)
	}

	r.SetLocator(loc)
	logs.Reset()
	if err := r.Recover(context.Background()); err != nil {
		t.Fatalf("later recover with working delete: %v", err)
	}
	if strings.Contains(logs.String(), failErr.Error()) {
		t.Fatalf("successful recover should not log the previous delete failure, got %q", logs.String())
	}
	items, err = loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range items {
		if b.RoomID == "broken" {
			t.Fatal("successful bad-key delete should remove the key from catalog")
		}
	}
	if !r.owned.has("mine") {
		t.Fatal("later recover should keep the restored valid room")
	}
}

func TestRecoverWhenInstanceGroupAlreadyExists(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	r1 := New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r1.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, _ := boundStub(t, bobID)
	if ent, err := r1.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	if err := app.GroupCreate(context.Background(), InstanceGroup(created.RoomID)); err != constants.ErrGroupAlreadyExists {
		t.Fatalf("fake GroupCreate should match Pitaya already-exists, err=%v", err)
	}

	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatalf("recover with existing group: %v", err)
	}
	if !r2.owned.has(created.RoomID) || r2.owned.owner(created.RoomID) != aliceID {
		t.Fatalf("rebind owner=%q has=%v", r2.owned.owner(created.RoomID), r2.owned.has(created.RoomID))
	}

	carolCtx, _ := boundStub(t, carolID)
	ent, err := r2.Enter(carolCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || ent.Code != 200 {
		t.Fatalf("enter after existing-group recover: %+v err=%v", ent, err)
	}
	kicked, err := r2.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err != nil || kicked.Code != 200 {
		t.Fatalf("kick after existing-group recover: %+v err=%v", kicked, err)
	}
}

func TestRecoverLegacyLocatorCannotRestoreOwner(t *testing.T) {
	app := newFakeApp("room-10")
	loc := NewMemoryLocator()
	if err := loc.Put(context.Background(), "legacy-room", "room-10"); err != nil {
		t.Fatal(err)
	}
	if err := app.GroupCreate(context.Background(), InstanceGroup("legacy-room")); err != nil {
		t.Fatal(err)
	}
	if err := app.GroupAddMember(context.Background(), InstanceGroup("legacy-room"), aliceID); err != nil {
		t.Fatal(err)
	}
	if err := app.GroupAddMember(context.Background(), InstanceGroup("legacy-room"), bobID); err != nil {
		t.Fatal(err)
	}

	r := New(app, "connector", nil)
	r.SetLocator(loc)
	if err := r.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !r.owned.has("legacy-room") {
		t.Fatal("legacy room should rebind")
	}

	guestCtx, _ := boundStub(t, carolID)
	ent, err := r.Enter(guestCtx, &EnterReq{RoomID: "legacy-room"})
	if err != nil || ent.Code != 200 {
		t.Fatalf("legacy enter: %+v err=%v", ent, err)
	}

	ownerCtx, _ := boundStub(t, aliceID)
	kicked, err := r.Kick(ownerCtx, &KickReq{RoomID: "legacy-room", UID: bobID})
	if err != nil || kicked.Code != 403 {
		t.Fatalf("legacy kick without owner uid: %+v err=%v", kicked, err)
	}
}

func TestMemoryLocatorPutPreservesOwner(t *testing.T) {
	t.Parallel()
	loc := NewMemoryLocator()
	ctx := context.Background()
	if err := loc.PutOwned(ctx, "r1", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	if err := loc.Put(ctx, "r1", "room-10"); err != nil {
		t.Fatal(err)
	}
	_, owner, found, err := loc.GetOwned(ctx, "r1")
	if err != nil || !found || owner != aliceID {
		t.Fatalf("owner=%q found=%v err=%v", owner, found, err)
	}
}
