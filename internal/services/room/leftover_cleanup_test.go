package room

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// leftoverApp 记录实例房广播的实际接收者和退组尝试。
type leftoverApp struct {
	*fakeApp
	recMu    sync.Mutex
	sent     []leftoverDelivery
	removals int
	// onRemove 在每次退组前调用。
	onRemove func(group, uid string)
}

type leftoverDelivery struct {
	route string
	uids  []string
	v     interface{}
}

func newLeftoverApp() *leftoverApp {
	return &leftoverApp{fakeApp: newFakeApp("room-10")}
}

func (a *leftoverApp) faults(membersFor string, remove bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.membersErr, a.membersFailIfPresent, a.removeMemberErr = nil, "", nil
	if membersFor != "" {
		a.membersErr = errors.New("group members failed")
		a.membersFailIfPresent = membersFor
	}
	if remove {
		a.removeMemberErr = errors.New("group remove failed")
	}
}

func (a *leftoverApp) GroupRemoveMember(ctx context.Context, group, uid string) error {
	a.recMu.Lock()
	a.removals++
	hook := a.onRemove
	a.recMu.Unlock()
	if hook != nil {
		hook(group, uid)
	}
	return a.fakeApp.GroupRemoveMember(ctx, group, uid)
}

func (a *leftoverApp) removalCount() int {
	a.recMu.Lock()
	defer a.recMu.Unlock()
	return a.removals
}

func (a *leftoverApp) GroupBroadcast(ctx context.Context, _, group, route string, v interface{}) error {
	members, err := a.fakeApp.GroupMembers(ctx, group)
	if err != nil {
		return err
	}
	a.record(route, members, v)
	return nil
}

func (a *leftoverApp) SendPushToUsers(route string, v interface{}, uids []string, _ string) ([]string, error) {
	a.record(route, uids, v)
	return nil, nil
}

func (a *leftoverApp) record(route string, uids []string, v interface{}) {
	a.recMu.Lock()
	defer a.recMu.Unlock()
	a.sent = append(a.sent, leftoverDelivery{route: route, uids: slices.Clone(uids), v: v})
}

func (a *leftoverApp) take() []leftoverDelivery {
	a.recMu.Lock()
	defer a.recMu.Unlock()
	out := a.sent
	a.sent = nil
	return out
}

// makeLeftover 让 uid 进房失败且回滚退组也失败。
func makeLeftover(t *testing.T, a *leftoverApp, r *Room, ctx context.Context, uid, roomID string) {
	t.Helper()
	a.faults(uid, true)
	if ent, err := r.Enter(ctx, &EnterReq{RoomID: roomID}); err == nil {
		t.Fatalf("enter %s should fail: %+v", roomID, ent)
	}
	a.faults("", false)
	if !inGroup(a.fakeApp, roomID, uid) {
		t.Fatalf("%s should stay as a leftover member of %s", uid, roomID)
	}
}

func startLeftoverLoop(t *testing.T, r *Room) {
	t.Helper()
	r.AfterInit()
	t.Cleanup(r.Shutdown)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSecondFailedRollbackKeepsFirstLeaveMarker(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	carolCtx, _ := boundStub("carol")
	roomA := mustCreateRoom(t, r, aliceCtx)
	roomB := mustCreateRoom(t, r, carolCtx)

	bobCtx, bob := boundStub("bob")
	makeLeftover(t, a, r, bobCtx, "bob", roomA)
	makeLeftover(t, a, r, bobCtx, "bob", roomB)

	removeFrontendSessionGroups(a, bob)
	for _, id := range []string{roomA, roomB} {
		if inGroup(a.fakeApp, id, "bob") {
			t.Fatalf("disconnect should remove leftover member from %s", id)
		}
	}
}

func TestLegacyLeaveMarkerKeptAlongsideNewLeftover(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	carolCtx, _ := boundStub("carol")
	roomA := mustCreateRoom(t, r, aliceCtx)
	roomB := mustCreateRoom(t, r, carolCtx)

	pool := session.NewSessionPool()
	bobCtx, bob := poolBound(t, pool, "bob")
	if err := a.GroupAddMember(context.Background(), InstanceGroup(roomA), "bob"); err != nil {
		t.Fatal(err)
	}
	_ = bob.Set("inst_leave_room_id", roomA)
	makeLeftover(t, a, r, bobCtx, "bob", roomB)

	// 模拟会话数据经 JSON 传到 connector。
	front := session.NewSessionPool().NewSession(nopSessionEntity{}, true)
	if err := front.Bind(context.Background(), "bob"); err != nil {
		t.Fatal(err)
	}
	if err := front.SetDataEncoded(bob.GetDataEncoded()); err != nil {
		t.Fatal(err)
	}
	removeFrontendSessionGroups(a, front)
	for _, id := range []string{roomA, roomB} {
		if inGroup(a.fakeApp, id, "bob") {
			t.Fatalf("disconnect should remove leftover member from %s", id)
		}
	}
}

func TestReconcileKeepsEachLiveLeaveMarker(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	rooms := make([]string, 3)
	for i := range rooms {
		ctx, _ := boundStub(fmt.Sprintf("owner%d", i))
		rooms[i] = mustCreateRoom(t, r, ctx)
	}
	bobCtx, bob := boundStub("bob")
	for _, id := range rooms {
		makeLeftover(t, a, r, bobCtx, "bob", id)
	}
	// rooms[0] 已不在组内，rooms[2] 重新绑定，rooms[1] 仍是 leftover。
	if err := a.GroupRemoveMember(context.Background(), InstanceGroup(rooms[0]), "bob"); err != nil {
		t.Fatal(err)
	}
	mustEnterRoom(t, r, bobCtx, rooms[2])
	if err := a.GroupAddMember(context.Background(), InstanceGroup(rooms[0]), "bob"); err != nil {
		t.Fatal(err)
	}
	removeFrontendSessionGroups(a, bob)
	if !inGroup(a.fakeApp, rooms[0], "bob") {
		t.Fatal("stale leave marker should have been cleared")
	}
	if inGroup(a.fakeApp, rooms[1], "bob") {
		t.Fatal("live leave marker should be kept for disconnect")
	}
	if inGroup(a.fakeApp, rooms[2], "bob") {
		t.Fatal("current room should be left on disconnect")
	}
}

func TestReconcilePushFailureRestoresAllLeaveMarkers(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	roomA := clusterCreate(t, r, newConnectorSession("alice"))
	roomB := clusterCreate(t, r, newConnectorSession("carol"))
	roomC := clusterCreate(t, r, newConnectorSession("dave"))
	bob := newConnectorSession("bob")
	for _, id := range []string{roomA, roomB} {
		ctx, _ := bob.request()
		makeLeftover(t, a, r, ctx, "bob", id)
	}
	if err := a.GroupRemoveMember(context.Background(), InstanceGroup(roomA), "bob"); err != nil {
		t.Fatal(err)
	}
	bob.failCall(2, false)
	ctx, s := bob.request()
	if _, err := r.Enter(ctx, &EnterReq{RoomID: roomC}); !errors.Is(err, errPush) {
		t.Fatalf("enter should fail on reconcile push, err=%v", err)
	}
	bob.heal()
	if err := a.GroupAddMember(context.Background(), InstanceGroup(roomA), "bob"); err != nil {
		t.Fatal(err)
	}
	removeFrontendSessionGroups(a, s)
	for _, id := range []string{roomA, roomB} {
		if inGroup(a.fakeApp, id, "bob") {
			t.Fatalf("rolled back reconcile should restore leave marker for %s", id)
		}
	}
}

func TestBackgroundRetryRemovesLeftoverMember(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, _ := boundStub("bob")
	makeLeftover(t, a, r, bobCtx, "bob", roomID)

	a.faults("", true)
	before := a.removalCount()
	startLeftoverLoop(t, r)
	waitFor(t, "a background removal attempt", func() bool { return a.removalCount() > before })
	if !inGroup(a.fakeApp, roomID, "bob") {
		t.Fatal("member should stay while removal keeps failing")
	}
	a.faults("", false)
	waitFor(t, "leftover member removal", func() bool { return !inGroup(a.fakeApp, roomID, "bob") })
	if !inGroup(a.fakeApp, roomID, "alice") || !r.owned.has(roomID) {
		t.Fatal("room and bound owner should stay")
	}
}

func TestBackgroundRetryKeepsReboundMember(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, bob := boundStub("bob")
	carolCtx, _ := boundStub("carol")
	makeLeftover(t, a, r, bobCtx, "bob", roomID)
	makeLeftover(t, a, r, carolCtx, "carol", roomID)
	mustEnterRoom(t, r, bobCtx, roomID)

	startLeftoverLoop(t, r)
	waitFor(t, "other leftover member removal", func() bool { return !inGroup(a.fakeApp, roomID, "carol") })
	if !inGroup(a.fakeApp, roomID, "bob") || sessionInstRoomID(bob) != roomID {
		t.Fatal("rebound member must not be removed")
	}
}

// TestBackgroundRetrySerializesWithEnter 让后台补退与 Enter 并发，成功进房的玩家必须留在组内。
func TestBackgroundRetrySerializesWithEnter(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, bob := boundStub("bob")
	makeLeftover(t, a, r, bobCtx, "bob", roomID)

	entered := make(chan error, 1)
	var once sync.Once
	a.recMu.Lock()
	a.onRemove = func(_, uid string) {
		if uid != "bob" {
			return
		}
		once.Do(func() {
			go func() {
				ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID})
				if err == nil && ent.Code != 200 {
					err = fmt.Errorf("enter code %d", ent.Code)
				}
				entered <- err
			}()
			select {
			case err := <-entered:
				entered <- fmt.Errorf("enter finished during background removal: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
	a.recMu.Unlock()
	startLeftoverLoop(t, r)
	select {
	case err := <-entered:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background removal and enter")
	}
	if !inGroup(a.fakeApp, roomID, "bob") || sessionInstRoomID(bob) != roomID {
		t.Fatal("successful enter must leave the player in the room")
	}
}

func TestLeftoverRetryStopsOnShutdown(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, _ := boundStub("bob")
	makeLeftover(t, a, r, bobCtx, "bob", roomID)

	a.faults("", true)
	before := a.removalCount()
	startLeftoverLoop(t, r)
	waitFor(t, "a background removal attempt", func() bool { return a.removalCount() > before })
	r.BeforeShutdown()
	r.Shutdown()
	r.AfterInit()
	stopped := a.removalCount()
	a.faults("", false)
	time.Sleep(1500 * time.Millisecond)
	if got := a.removalCount(); got != stopped || !inGroup(a.fakeApp, roomID, "bob") {
		t.Fatalf("retry should stop after shutdown: removals %d -> %d", stopped, got)
	}
}

func TestLeftoverMemberDoesNotCountTowardCapacity(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	roomID := mustCreateRoom(t, r, aliceCtx)
	for i := 1; i < defaultMaxInstanceMembers-1; i++ {
		ctx, _ := boundStub(fmt.Sprintf("p%d", i))
		mustEnterRoom(t, r, ctx, roomID)
	}
	bobCtx, bob := boundStub("bob")
	makeLeftover(t, a, r, bobCtx, "bob", roomID)

	carolCtx, _ := boundStub("carol")
	mustEnterRoom(t, r, carolCtx, roomID)

	ent, err := r.Enter(bobCtx, &EnterReq{RoomID: roomID})
	if err != nil || ent.Code != 403 {
		t.Fatalf("leftover re-enter into a full room should be rejected: %+v err=%v", ent, err)
	}
	if got := sessionInstRoomID(bob); got != "" {
		t.Fatalf("rejected re-enter should stay unbound, got %q", got)
	}
	mustExitRoom(t, r, carolCtx, roomID)
	mustEnterRoom(t, r, bobCtx, roomID)
}

type membersSession struct {
	*stubSession
	members []string
}

func (s *membersSession) Push(route string, v interface{}) error {
	if m, ok := v.(*AllMembers); ok && route == "onMembers" {
		s.members = slices.Clone(m.Members)
	}
	return nil
}

func TestLeftoverMemberExcludedFromBroadcasts(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub("alice")
	roomID := mustCreateRoom(t, r, aliceCtx)
	daveCtx, _ := boundStub("dave")
	mustEnterRoom(t, r, daveCtx, roomID)
	bobCtx, _ := boundStub("bob")
	makeLeftover(t, a, r, bobCtx, "bob", roomID)
	a.take()

	requireExcluded := func(routes ...string) {
		t.Helper()
		seen := map[string]bool{}
		for _, d := range a.take() {
			if d.route == "onKicked" && slices.Equal(d.uids, []string{"dave"}) {
				continue
			}
			seen[d.route] = true
			if slices.Contains(d.uids, "bob") {
				t.Fatalf("%s reached leftover member: %v", d.route, d.uids)
			}
			if !slices.Contains(d.uids, "alice") {
				t.Fatalf("%s missed bound owner: %v", d.route, d.uids)
			}
			if m, ok := d.v.(*AllMembers); ok && slices.Contains(m.Members, "bob") {
				t.Fatalf("%s listed leftover member: %v", d.route, m.Members)
			}
		}
		for _, route := range routes {
			if !seen[route] {
				t.Fatalf("missing %s", route)
			}
		}
	}

	r.Say(aliceCtx, &SayReq{RoomID: roomID, Content: "hi"})
	requireExcluded("onMessage")

	_, stub := boundStub("carol")
	carol := &membersSession{stubSession: stub}
	carolCtx := context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(carol))
	mustEnterRoom(t, r, carolCtx, roomID)
	if len(carol.members) == 0 || slices.Contains(carol.members, "bob") {
		t.Fatalf("onMembers should list bound members only: %v", carol.members)
	}
	requireExcluded("onNewUser")

	if k, err := r.Kick(aliceCtx, &KickReq{RoomID: roomID, UID: "dave"}); err != nil || k.Code != 200 {
		t.Fatalf("kick: %+v err=%v", k, err)
	}
	requireExcluded("onMembers", "onKicked")

	mustEnterRoom(t, r, bobCtx, roomID)
	a.take()
	r.Say(aliceCtx, &SayReq{RoomID: roomID, Content: "again"})
	sent := a.take()
	if len(sent) != 1 || !slices.Contains(sent[0].uids, "bob") {
		t.Fatalf("rebound member should receive broadcasts: %+v", sent)
	}
}

func TestBackgroundRetryKeepsRevokedStaleBind(t *testing.T) {
	t.Parallel()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	roomID := emptyRoom(t, app, r)
	bob := newConnectorSession("bob")
	staleLeftover(t, app, r, bob, roomID)

	startLeftoverLoop(t, r)
	waitFor(t, "leftover member removal", func() bool { return !inGroup(app, roomID, "bob") })
	r.Shutdown()
	if !r.owned.isRevoked(roomID, "bob") {
		t.Fatal("revoked bind should stay until the session is cleaned up")
	}
	requireExitKeepsRoom(t, r, bob, roomID)
}
