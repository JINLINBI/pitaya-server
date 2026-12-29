package room

import (
	"bytes"
	"context"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newTTLLocator(t *testing.T, ttl time.Duration) (*MemoryLocator, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)}
	loc := NewTTLMemoryLocator(ttl)
	loc.setNow(clk.Now)
	return loc, clk
}

func TestLocatorLeaseTTLLongerThanDrain(t *testing.T) {
	t.Parallel()
	if LocatorLeaseTTL <= 15*time.Second {
		t.Fatalf("lease ttl %s must exceed default drain 15s", LocatorLeaseTTL)
	}
	if LocatorRefreshInterval <= 0 || LocatorRefreshInterval >= LocatorLeaseTTL {
		t.Fatalf("refresh interval %s ttl %s", LocatorRefreshInterval, LocatorLeaseTTL)
	}
}

func TestLiveOwnerKeepsDirectoryEntry(t *testing.T) {
	ttl := 2 * time.Minute
	loc, clk := newTTLLocator(t, ttl)
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	// 存活 owner 在超过一个 TTL 的时间里持续续租，目录项必须还在。
	steps := 5
	for i := 0; i < steps; i++ {
		clk.Advance(ttl / 2)
		if err := r.KeepLocatorAlive(context.Background()); err != nil {
			t.Fatal(err)
		}
		sid, found, err := loc.Lookup(context.Background(), created.RoomID)
		if err != nil || !found || sid != "room-10" {
			t.Fatalf("live owner step %d sid=%q found=%v err=%v", i, sid, found, err)
		}
	}
}

func TestRestartWithinLeaseWindowRestoresRooms(t *testing.T) {
	ttl := 2 * time.Minute
	loc, clk := newTTLLocator(t, ttl)
	app := newFakeApp("room-10")
	r1 := New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r1.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	// 模拟 owner 退出：停止续租，但推进时间仍短于租约。
	clk.Advance(ttl / 2)

	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("window lookup sid=%q found=%v err=%v", sid, found, err)
	}

	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !r2.owned.has(created.RoomID) || r2.owned.owner(created.RoomID) != aliceID {
		t.Fatalf("restart within window should restore owner=%q", r2.owned.owner(created.RoomID))
	}

	carolCtx, _ := boundStub(t, carolID)
	ent, err := r2.Enter(carolCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || ent.Code != 200 {
		t.Fatalf("enter after window restart: %+v err=%v", ent, err)
	}
}

func TestExpiredOwnerKeysTreatedAsGone(t *testing.T) {
	ttl := 2 * time.Minute
	loc, clk := newTTLLocator(t, ttl)
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	clk.Advance(ttl + time.Second)

	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || found || sid != "" {
		t.Fatalf("expired lookup sid=%q found=%v err=%v", sid, found, err)
	}
	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range items {
		if b.RoomID == created.RoomID {
			t.Fatal("expired key should be removed from catalog")
		}
	}

	r2 := New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r2.owned.has(created.RoomID) {
		t.Fatal("restart after lease expiry must not restore retired rooms")
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r2.Lookup(guestCtx, &LookupReq{RoomID: created.RoomID})
	if err != nil || look.Code != 404 {
		t.Fatalf("lookup after expiry: %+v err=%v", look, err)
	}
}

func TestRetiredRoomRouteDoesNotHangOnDeadOwner(t *testing.T) {
	ttl := 2 * time.Minute
	loc, clk := newTTLLocator(t, ttl)
	ctx := context.Background()
	if err := loc.PutOwned(ctx, "rid-dead", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}

	// 即使服务发现仍列出已下线的 owner，过期后也不得把请求粘过去。
	servers := map[string]*cluster.Server{
		"room-10": {ID: "room-10"},
		"room-11": {ID: "room-11"},
	}

	clk.Advance(ttl / 2)
	sv, err := SelectRoomServer(ctx, []byte(`{"roomId":"rid-dead"}`), servers, loc.Lookup)
	if err != nil || sv == nil || sv.ID != "room-10" {
		t.Fatalf("within window should still resolve live directory: sv=%v err=%v", sv, err)
	}

	clk.Advance(ttl)

	done := make(chan error, 1)
	go func() {
		got, routeErr := SelectRoomServer(ctx, []byte(`{"roomId":"rid-dead"}`), servers, loc.Lookup)
		if routeErr == nil {
			done <- errString("retired room routed to " + got.ID)
			return
		}
		if got != nil {
			done <- errString("retired room selected server " + got.ID)
			return
		}
		got, routeErr = SelectRoomServer(ctx, []byte(`{"roomId":"rid-dead","serverId":"room-10"}`), servers, loc.Lookup)
		if routeErr == nil {
			done <- errString("retired room with sticky serverId routed to " + got.ID)
			return
		}
		if got != nil {
			done <- errString("retired room with sticky serverId selected server " + got.ID)
			return
		}
		done <- routeErr
	}()

	select {
	case routeErr := <-done:
		if routeErr == nil {
			t.Fatal("retired room should fail route")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("retired room route hung on dead owner")
	}
}

func TestExpiredDirectoryFailsEvenWithStickyServerID(t *testing.T) {
	ttl := 2 * time.Minute
	loc, clk := newTTLLocator(t, ttl)
	ctx := context.Background()
	if err := loc.PutOwned(ctx, "rid-sticky", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	servers := map[string]*cluster.Server{
		"room-10": {ID: "room-10"},
		"room-11": {ID: "room-11"},
	}

	sv, err := SelectRoomServer(ctx, []byte(`{"roomId":"rid-sticky","serverId":"room-10"}`), servers, loc.Lookup)
	if err != nil || sv == nil || sv.ID != "room-10" {
		t.Fatalf("matching sticky before expiry: sv=%v err=%v", sv, err)
	}

	clk.Advance(ttl + time.Second)
	if _, err := SelectRoomServer(ctx, []byte(`{"roomId":"rid-sticky","serverId":"room-10"}`), servers, loc.Lookup); err == nil {
		t.Fatal("expired directory must fail even when sticky serverId still names the old owner")
	}

	sessCtx := sessionRoomCtx("rid-sticky")
	if _, err := SelectRoomServerForRoute(sessCtx, "exit", []byte(`{"serverId":"room-10"}`), servers, loc.Lookup); err == nil {
		t.Fatal("expired session room must fail even when sticky serverId still names the old owner")
	}
	if _, err := SelectRoomServerForRoute(sessCtx, "kick", []byte(`{"serverId":"room-10"}`), servers, loc.Lookup); err == nil {
		t.Fatal("expired session room kick must fail even when sticky serverId still names the old owner")
	}
}

func TestKeepAliveKeepsLiveRoomDirectoryKey(t *testing.T) {
	ttl := 2 * time.Minute
	loc, clk := newTTLLocator(t, ttl)
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	clk.Advance(ttl / 2)
	if err := r.KeepLocatorAlive(context.Background()); err != nil {
		t.Fatal(err)
	}
	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("live room key sid=%q found=%v err=%v", sid, found, err)
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("live room must stay in owner registry")
	}
}

// gatedPutLocator 在首次 PutOwned 卡住，用来把续租回写与空房回收叠在同一窗口。
type gatedPutLocator struct {
	Locator
	entered chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (g *gatedPutLocator) PutOwned(ctx context.Context, roomID, serverID, owner string) error {
	g.once.Do(func() { close(g.entered) })
	<-g.release
	return g.Locator.PutOwned(ctx, roomID, serverID, owner)
}

func (g *gatedPutLocator) RefreshOwner(ctx context.Context, serverID string) error {
	if refresher, ok := g.Locator.(ownerRefresher); ok {
		return refresher.RefreshOwner(ctx, serverID)
	}
	return nil
}

// failingKeepAlivePutLocator 让续租回写目录失败，键仍留在底层 locator。
type failingKeepAlivePutLocator struct {
	Locator
	err error
}

func (f *failingKeepAlivePutLocator) PutOwned(context.Context, string, string, string) error {
	if f.err != nil {
		return f.err
	}
	return errString("directory keepalive put failed")
}

func (f *failingKeepAlivePutLocator) RefreshOwner(ctx context.Context, serverID string) error {
	if refresher, ok := f.Locator.(ownerRefresher); ok {
		return refresher.RefreshOwner(ctx, serverID)
	}
	return nil
}

func TestLocatorKeepAliveTickLogsAndReturnsPutOwnedError(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	failErr := errString("directory keepalive put failed")
	r.SetLocator(&failingKeepAlivePutLocator{Locator: loc, err: failErr})

	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	keepErr := r.keepLocatorAliveTick()
	if keepErr == nil {
		t.Fatal("keepalive tick must not discard KeepLocatorAlive error")
	}
	if keepErr.Error() != failErr.Error() {
		t.Fatalf("keepalive tick err=%v want %v", keepErr, failErr)
	}
	if !strings.Contains(logs.String(), failErr.Error()) {
		t.Fatalf("keepalive tick must log the failure, got %q", logs.String())
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("failed keepalive must keep the live room in owner registry")
	}

	r.SetLocator(loc)
	logs.Reset()
	if err := r.keepLocatorAliveTick(); err != nil {
		t.Fatalf("later keepalive tick should refresh remaining registry rooms: %v", err)
	}
	if strings.Contains(logs.String(), failErr.Error()) {
		t.Fatalf("successful keepalive tick should not log the previous failure, got %q", logs.String())
	}
	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("later keepalive must refresh live room key sid=%q found=%v err=%v", sid, found, err)
	}
}

func TestReclaimRacingKeepAliveLeavesDirectoryKeyGone(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	r.SetLocator(&gatedPutLocator{Locator: loc, entered: entered, release: release})

	keepErr := make(chan error, 1)
	go func() {
		keepErr <- r.KeepLocatorAlive(context.Background())
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("keepalive did not rewrite directory")
	}

	exitDone := make(chan error, 1)
	go func() {
		_, exitErr := r.Exit(ownerCtx, &ExitReq{RoomID: created.RoomID})
		exitDone <- exitErr
	}()

	// 旧实现会在快照后放开 instMu，exit 能在 Put 完成前删掉目录键。
	select {
	case err := <-exitDone:
		if err != nil {
			t.Fatalf("exit during gated keepalive: %v", err)
		}
		exitDone = nil
	case <-time.After(200 * time.Millisecond):
	}

	close(release)

	if err := <-keepErr; err != nil {
		t.Fatal(err)
	}
	if exitDone != nil {
		if err := <-exitDone; err != nil {
			t.Fatalf("exit after keepalive: %v", err)
		}
	}

	if err := r.KeepLocatorAlive(context.Background()); err != nil {
		t.Fatal(err)
	}
	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || found || sid != "" {
		t.Fatalf("reclaimed key rewritten sid=%q found=%v err=%v", sid, found, err)
	}
	if r.owned.has(created.RoomID) {
		t.Fatal("reclaimed room must leave owner registry")
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: created.RoomID})
	if err != nil || look.Code != 404 {
		t.Fatalf("lookup after reclaim race: %+v err=%v", look, err)
	}
}

// failingDeleteLocator 模拟目录 Delete 失败，键仍留在底层 locator。
type failingDeleteLocator struct {
	Locator
	err error
}

func (f *failingDeleteLocator) Delete(context.Context, string) error {
	if f.err != nil {
		return f.err
	}
	return errString("directory delete failed")
}

func (f *failingDeleteLocator) RefreshOwner(ctx context.Context, serverID string) error {
	if refresher, ok := f.Locator.(ownerRefresher); ok {
		return refresher.RefreshOwner(ctx, serverID)
	}
	return nil
}

func TestFailedDirectoryDeleteKeepsOwnedRoom(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(&failingDeleteLocator{Locator: loc})

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	left, err := r.Exit(ownerCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || left.Code != 200 {
		t.Fatalf("exit: %+v err=%v", left, err)
	}

	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("failed delete must keep directory key sid=%q found=%v err=%v", sid, found, err)
	}
	if found && !r.owned.has(created.RoomID) {
		t.Fatal("failed directory delete must not leave lookup succeeding against a room the owner dropped")
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("failed directory delete must keep the empty room owned")
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: created.RoomID})
	if err != nil || look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("lookup after failed reclaim: %+v err=%v", look, err)
	}

	r.SetLocator(loc)
	reenter, err := r.Enter(ownerCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || reenter.Code != 200 {
		t.Fatalf("reenter after failed reclaim: %+v err=%v", reenter, err)
	}
	left, err = r.Exit(ownerCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || left.Code != 200 {
		t.Fatalf("retry reclaim: %+v err=%v", left, err)
	}
	sid, found, err = loc.Lookup(context.Background(), created.RoomID)
	if err != nil || found || sid != "" {
		t.Fatalf("successful reclaim must delete directory key sid=%q found=%v err=%v", sid, found, err)
	}
	if r.owned.has(created.RoomID) {
		t.Fatal("successful reclaim must drop owner registry")
	}
	look, err = r.Lookup(guestCtx, &LookupReq{RoomID: created.RoomID})
	if err != nil || look.Code != 404 {
		t.Fatalf("lookup after successful reclaim: %+v err=%v", look, err)
	}
}

func TestCreateRollbackFailedDeleteDoesNotDropOwnedRoom(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	app.addMemberErr = errString("group add member failed")
	r := New(app, "connector", nil)
	r.SetLocator(&failingDeleteLocator{Locator: loc})

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when GroupAddMember fails: %+v", created)
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("failed rollback delete should leave the directory key, got %d", len(items))
	}
	roomID := items[0].RoomID
	sid, found, err := loc.Lookup(context.Background(), roomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("failed delete must keep directory key sid=%q found=%v err=%v", sid, found, err)
	}
	if found && !r.owned.has(roomID) {
		t.Fatal("failed directory delete must not leave lookup succeeding against a room the owner dropped")
	}
	if !r.owned.has(roomID) {
		t.Fatal("failed directory delete during create rollback must keep the room owned")
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: roomID})
	if err != nil || look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("lookup after failed create rollback: %+v err=%v", look, err)
	}
}

// writeThenFailPutOwnedLocator 先把目录键写入底层 locator，再返回错误。
// 用来模拟 etcd Put 已生效但客户端看到超时/失败。
type writeThenFailPutOwnedLocator struct {
	Locator
	err    error
	roomID string
}

func (w *writeThenFailPutOwnedLocator) PutOwned(ctx context.Context, roomID, serverID, owner string) error {
	if err := w.Locator.PutOwned(ctx, roomID, serverID, owner); err != nil {
		return err
	}
	w.roomID = roomID
	if w.err != nil {
		return w.err
	}
	return errString("directory put failed after write")
}

func (w *writeThenFailPutOwnedLocator) RefreshOwner(ctx context.Context, serverID string) error {
	if refresher, ok := w.Locator.(ownerRefresher); ok {
		return refresher.RefreshOwner(ctx, serverID)
	}
	return nil
}

func TestCreatePutOwnedWriteThenFailDoesNotDropOwnedWithoutDeletingKey(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	putLoc := &writeThenFailPutOwnedLocator{Locator: loc}
	r := New(app, "connector", nil)
	r.SetLocator(putLoc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when PutOwned fails after write: %+v", created)
	}
	if putLoc.roomID == "" {
		t.Fatal("PutOwned should have written the directory key before failing")
	}

	roomID := putLoc.roomID
	sid, found, lookupErr := loc.Lookup(context.Background(), roomID)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if found && !r.owned.has(roomID) {
		t.Fatal("PutOwned write-then-fail must not leave lookup succeeding against a room the owner dropped")
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: roomID})
	if err != nil {
		t.Fatal(err)
	}
	if !r.owned.has(roomID) {
		if found || sid != "" {
			t.Fatalf("dropped room must leave directory key gone sid=%q found=%v", sid, found)
		}
		if look.Code != 404 {
			t.Fatalf("lookup after successful PutOwned cleanup: %+v", look)
		}
		return
	}
	if !found || sid != "room-10" {
		t.Fatalf("kept room after failed delete must keep directory key sid=%q found=%v", sid, found)
	}
	if look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("lookup of kept room after PutOwned write-then-fail: %+v", look)
	}
}

func TestCreatePutOwnedWriteThenFailDeletesDirectoryKey(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	putLoc := &writeThenFailPutOwnedLocator{Locator: loc}
	r := New(app, "connector", nil)
	r.SetLocator(putLoc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when PutOwned fails after write: %+v", created)
	}
	if putLoc.roomID == "" {
		t.Fatal("PutOwned should have written the directory key before failing")
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("successful PutOwned cleanup must delete directory keys, got %+v", items)
	}
	if ids := r.owned.ids(); len(ids) != 0 {
		t.Fatalf("successful PutOwned cleanup must drop owner registry, got %v", ids)
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: putLoc.roomID})
	if err != nil || look.Code != 404 {
		t.Fatalf("lookup after successful PutOwned cleanup: %+v err=%v", look, err)
	}
}

func TestCreatePutOwnedWriteThenFailFailedDeleteKeepsOwnedRoom(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	putLoc := &writeThenFailPutOwnedLocator{Locator: &failingDeleteLocator{Locator: loc}}
	r := New(app, "connector", nil)
	r.SetLocator(putLoc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when PutOwned fails after write: %+v", created)
	}
	if putLoc.roomID == "" {
		t.Fatal("PutOwned should have written the directory key before failing")
	}

	roomID := putLoc.roomID
	sid, found, err := loc.Lookup(context.Background(), roomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("failed delete must keep directory key sid=%q found=%v err=%v", sid, found, err)
	}
	if found && !r.owned.has(roomID) {
		t.Fatal("failed directory delete must not leave lookup succeeding against a room the owner dropped")
	}
	if !r.owned.has(roomID) {
		t.Fatal("failed directory delete after PutOwned write-then-fail must keep the room owned")
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: roomID})
	if err != nil || look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("lookup after failed PutOwned cleanup: %+v err=%v", look, err)
	}
}

func TestCreateRollbackDeletesDirectoryKey(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	app.addMemberErr = errString("group add member failed")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when GroupAddMember fails: %+v", created)
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("successful create rollback must delete directory keys, got %+v", items)
	}
	if ids := r.owned.ids(); len(ids) != 0 {
		t.Fatalf("successful create rollback must drop owner registry, got %v", ids)
	}
}

func TestCapacityPruneFailedDeleteKeepsOwnedRoom(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(&gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{MaxRoomsPerProcess: 1}})
	r := New(app, "connector", func() *gencfg.Tables { return ptr.Load() })
	r.SetLocator(&failingDeleteLocator{Locator: loc})

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	left, err := r.Exit(ownerCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || left.Code != 200 {
		t.Fatalf("exit: %+v err=%v", left, err)
	}
	if ownerSess.Get(SessionInstRoomID) != "" {
		t.Fatal("exit should clear session room")
	}

	otherCtx, _ := boundStub(t, carolID)
	next, err := r.Create(otherCtx, &CreateReq{})
	if err != nil {
		t.Fatal(err)
	}
	if next.Code != 503 {
		t.Fatalf("capacity prune with failed delete should not free a still-advertised room: %+v", next)
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("capacity prune must not drop a room whose directory delete failed")
	}
	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("pruned-but-kept key sid=%q found=%v err=%v", sid, found, err)
	}
}

func TestCreateGroupMembersFailDoesNotLeaveCreatorBound(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	app.membersErr = errString("group members failed")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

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
	if len(items) != 0 {
		t.Fatalf("successful GroupMembers cleanup must delete directory keys, got %+v", items)
	}
	if ids := r.owned.ids(); len(ids) != 0 {
		t.Fatalf("successful GroupMembers cleanup must drop owner registry, got %v", ids)
	}

	app.membersErr = nil
	next, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || next.Code != 200 || next.RoomID == "" {
		t.Fatalf("later Create after unbound failed Create: %+v err=%v", next, err)
	}
}

func TestCreateGroupMembersFailFailedDeleteKeepsOwnedRoomUnbindsCreator(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	app.membersErr = errString("group members failed")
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
	sid, found, err := loc.Lookup(context.Background(), roomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("failed delete must keep directory key sid=%q found=%v err=%v", sid, found, err)
	}
	if found && !r.owned.has(roomID) {
		t.Fatal("failed directory delete must not leave lookup succeeding against a room the owner dropped")
	}
	if !r.owned.has(roomID) {
		t.Fatal("failed directory delete during GroupMembers rollback must keep the room owned")
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: roomID})
	if err != nil || look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("lookup after failed GroupMembers rollback: %+v err=%v", look, err)
	}

	app.membersErr = nil
	next, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || next.Code != 200 || next.RoomID == "" {
		t.Fatalf("later Create after unbound failed Create: %+v err=%v", next, err)
	}
}

func TestOwnerDowntimeKeepsDirectoryUntilExpiry(t *testing.T) {
	ttl := 2 * time.Minute
	loc, clk := newTTLLocator(t, ttl)
	if err := loc.PutOwned(context.Background(), "rid-1", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	clk.Advance(ttl - time.Second)
	sid, found, err := loc.Lookup(context.Background(), "rid-1")
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("downtime within window sid=%q found=%v err=%v", sid, found, err)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
