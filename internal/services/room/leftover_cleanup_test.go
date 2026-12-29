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
	aliceCtx, _ := boundStub(t, aliceID)
	carolCtx, _ := boundStub(t, carolID)
	roomA := mustCreateRoom(t, r, aliceCtx)
	roomB := mustCreateRoom(t, r, carolCtx)

	bobCtx, bob := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomA)
	makeLeftover(t, a, r, bobCtx, bobID, roomB)

	removeFrontendSessionGroups(a, bob)
	for _, id := range []string{roomA, roomB} {
		if inGroup(a.fakeApp, id, bobID) {
			t.Fatalf("disconnect should remove leftover member from %s", id)
		}
	}
}

func TestLegacyLeaveMarkerKeptAlongsideNewLeftover(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	carolCtx, _ := boundStub(t, carolID)
	roomA := mustCreateRoom(t, r, aliceCtx)
	roomB := mustCreateRoom(t, r, carolCtx)

	pool := session.NewSessionPool()
	bobCtx, bob := poolBound(t, pool, bobID)
	if err := a.GroupAddMember(context.Background(), InstanceGroup(roomA), bobID); err != nil {
		t.Fatal(err)
	}
	_ = bob.Set("inst_leave_room_id", roomA)
	makeLeftover(t, a, r, bobCtx, bobID, roomB)

	// 模拟会话数据经 JSON 传到 connector。
	front := session.NewSessionPool().NewSession(nopSessionEntity{}, true)
	if err := front.Bind(context.Background(), bobID); err != nil {
		t.Fatal(err)
	}
	if err := front.SetDataEncoded(bob.GetDataEncoded()); err != nil {
		t.Fatal(err)
	}
	removeFrontendSessionGroups(a, front)
	for _, id := range []string{roomA, roomB} {
		if inGroup(a.fakeApp, id, bobID) {
			t.Fatalf("disconnect should remove leftover member from %s", id)
		}
	}
}

func TestReconcileKeepsEachLiveLeaveMarker(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	owners := []string{carolID, daveID, erinID}
	useRoomPlayers(t, append(owners, bobID)...)
	rooms := make([]string, len(owners))
	for i, uid := range owners {
		ctx, _ := boundStub(t, uid)
		rooms[i] = mustCreateRoom(t, r, ctx)
	}
	bobCtx, bob := boundStub(t, bobID)
	for _, id := range rooms {
		makeLeftover(t, a, r, bobCtx, bobID, id)
	}
	// rooms[0] 已不在组内，rooms[2] 重新绑定，rooms[1] 仍是 leftover。
	if err := a.GroupRemoveMember(context.Background(), InstanceGroup(rooms[0]), bobID); err != nil {
		t.Fatal(err)
	}
	mustEnterRoom(t, r, bobCtx, rooms[2])
	if err := a.GroupAddMember(context.Background(), InstanceGroup(rooms[0]), bobID); err != nil {
		t.Fatal(err)
	}
	removeFrontendSessionGroups(a, bob)
	if !inGroup(a.fakeApp, rooms[0], bobID) {
		t.Fatal("stale leave marker should have been cleared")
	}
	if inGroup(a.fakeApp, rooms[1], bobID) {
		t.Fatal("live leave marker should be kept for disconnect")
	}
	if inGroup(a.fakeApp, rooms[2], bobID) {
		t.Fatal("current room should be left on disconnect")
	}
}

func TestReconcilePushFailureRestoresAllLeaveMarkers(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	roomA := clusterCreate(t, r, newConnectorSession(t, aliceID))
	roomB := clusterCreate(t, r, newConnectorSession(t, carolID))
	roomC := clusterCreate(t, r, newConnectorSession(t, daveID))
	bob := newConnectorSession(t, bobID)
	for _, id := range []string{roomA, roomB} {
		ctx, _ := bob.request()
		makeLeftover(t, a, r, ctx, bobID, id)
	}
	if err := a.GroupRemoveMember(context.Background(), InstanceGroup(roomA), bobID); err != nil {
		t.Fatal(err)
	}
	bob.failCall(2, false)
	ctx, s := bob.request()
	if _, err := r.Enter(ctx, &EnterReq{RoomID: roomC}); !errors.Is(err, errPush) {
		t.Fatalf("enter should fail on reconcile push, err=%v", err)
	}
	bob.heal()
	if err := a.GroupAddMember(context.Background(), InstanceGroup(roomA), bobID); err != nil {
		t.Fatal(err)
	}
	removeFrontendSessionGroups(a, s)
	for _, id := range []string{roomA, roomB} {
		if inGroup(a.fakeApp, id, bobID) {
			t.Fatalf("rolled back reconcile should restore leave marker for %s", id)
		}
	}
}

func TestBackgroundRetryRemovesLeftoverMember(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, _ := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)

	a.faults("", true)
	before := a.removalCount()
	startLeftoverLoop(t, r)
	waitFor(t, "a background removal attempt", func() bool { return a.removalCount() > before })
	if !inGroup(a.fakeApp, roomID, bobID) {
		t.Fatal("member should stay while removal keeps failing")
	}
	a.faults("", false)
	waitFor(t, "leftover member removal", func() bool { return !inGroup(a.fakeApp, roomID, bobID) })
	if !inGroup(a.fakeApp, roomID, aliceID) || !r.owned.has(roomID) {
		t.Fatal("room and bound owner should stay")
	}
}

func TestBackgroundRetryKeepsReboundMember(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, bob := boundStub(t, bobID)
	carolCtx, _ := boundStub(t, carolID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)
	makeLeftover(t, a, r, carolCtx, carolID, roomID)
	mustEnterRoom(t, r, bobCtx, roomID)

	startLeftoverLoop(t, r)
	waitFor(t, "other leftover member removal", func() bool { return !inGroup(a.fakeApp, roomID, carolID) })
	if !inGroup(a.fakeApp, roomID, bobID) || sessionInstRoomID(bob) != roomID {
		t.Fatal("rebound member must not be removed")
	}
}

// TestBackgroundRetrySerializesWithEnter 让后台补退与 Enter 并发，成功进房的玩家必须留在组内。
func TestBackgroundRetrySerializesWithEnter(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, bob := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)

	entered := make(chan error, 1)
	var once sync.Once
	a.recMu.Lock()
	a.onRemove = func(_, uid string) {
		if uid != bobID {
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
	if !inGroup(a.fakeApp, roomID, bobID) || sessionInstRoomID(bob) != roomID {
		t.Fatal("successful enter must leave the player in the room")
	}
}

func TestLeftoverRetryStopsOnShutdown(t *testing.T) {
	t.Parallel()
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, _ := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)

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
	if got := a.removalCount(); got != stopped || !inGroup(a.fakeApp, roomID, bobID) {
		t.Fatalf("retry should stop after shutdown: removals %d -> %d", stopped, got)
	}
}

func TestLeftoverMemberDoesNotCountTowardCapacity(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	filler := make([]string, 0, defaultMaxInstanceMembers-2)
	for i := 1; i < defaultMaxInstanceMembers-1; i++ {
		filler = append(filler, extraPlayerID(i))
	}
	useRoomPlayers(t, filler...)
	for _, uid := range filler {
		ctx, _ := boundStub(t, uid)
		mustEnterRoom(t, r, ctx, roomID)
	}
	bobCtx, bob := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)

	carolCtx, _ := boundStub(t, carolID)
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
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	daveCtx, _ := boundStub(t, daveID)
	mustEnterRoom(t, r, daveCtx, roomID)
	bobCtx, _ := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)
	a.take()

	requireExcluded := func(routes ...string) {
		t.Helper()
		seen := map[string]bool{}
		for _, d := range a.take() {
			if d.route == "onKicked" && slices.Equal(d.uids, []string{daveID}) {
				continue
			}
			seen[d.route] = true
			if slices.Contains(d.uids, bobID) {
				t.Fatalf("%s reached leftover member: %v", d.route, d.uids)
			}
			if !slices.Contains(d.uids, aliceID) {
				t.Fatalf("%s missed bound owner: %v", d.route, d.uids)
			}
			if m, ok := d.v.(*AllMembers); ok && slices.Contains(m.Members, bobID) {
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

	_, stub := boundStub(t, carolID)
	carol := &membersSession{stubSession: stub}
	carolCtx := context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(carol))
	mustEnterRoom(t, r, carolCtx, roomID)
	if len(carol.members) == 0 || slices.Contains(carol.members, bobID) {
		t.Fatalf("onMembers should list bound members only: %v", carol.members)
	}
	requireExcluded("onNewUser")

	if k, err := r.Kick(aliceCtx, &KickReq{RoomID: roomID, UID: daveID}); err != nil || k.Code != 200 {
		t.Fatalf("kick: %+v err=%v", k, err)
	}
	requireExcluded("onMembers", "onKicked")

	mustEnterRoom(t, r, bobCtx, roomID)
	a.take()
	r.Say(aliceCtx, &SayReq{RoomID: roomID, Content: "again"})
	sent := a.take()
	if len(sent) != 1 || !slices.Contains(sent[0].uids, bobID) {
		t.Fatalf("rebound member should receive broadcasts: %+v", sent)
	}
}

func TestBackgroundRetryKeepsRevokedStaleBind(t *testing.T) {
	t.Parallel()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	roomID := emptyRoom(t, app, r)
	bob := newConnectorSession(t, bobID)
	staleLeftover(t, app, r, bob, roomID)

	startLeftoverLoop(t, r)
	waitFor(t, "leftover member removal", func() bool { return !inGroup(app, roomID, bobID) })
	r.Shutdown()
	if !r.owned.isRevoked(roomID, bobID) {
		t.Fatal("revoked bind should stay until the session is cleaned up")
	}
	requireExitKeepsRoom(t, r, bob, roomID)
}
