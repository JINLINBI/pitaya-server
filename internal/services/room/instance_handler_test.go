package room

import (
	"context"
	"net"
	"sync"
	"testing"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/protos"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type fakeApp struct {
	id                   string
	mu                   sync.Mutex
	groups               map[string]map[string]struct{}
	broadcasts           []fakeBroadcast
	pushes               []fakePush
	addMemberErr         error
	membersErr           error
	membersFailIfPresent string
	removeMemberErr      error
}

type fakeBroadcast struct {
	group string
	route string
}

type fakePush struct {
	route string
	uids  []string
}

func newFakeApp(id string) *fakeApp {
	return &fakeApp{id: id, groups: make(map[string]map[string]struct{})}
}

func (f *fakeApp) GetServerID() string { return f.id }

func (f *fakeApp) GroupCreate(_ context.Context, groupName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; ok {
		return constants.ErrGroupAlreadyExists
	}
	f.groups[groupName] = make(map[string]struct{})
	return nil
}

func (f *fakeApp) GroupDelete(_ context.Context, groupName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; !ok {
		return constants.ErrGroupNotFound
	}
	delete(f.groups, groupName)
	return nil
}

func (f *fakeApp) GroupAddMember(_ context.Context, groupName, uid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addMemberErr != nil {
		return f.addMemberErr
	}
	g, ok := f.groups[groupName]
	if !ok {
		return constants.ErrGroupNotFound
	}
	if _, in := g[uid]; in {
		return constants.ErrMemberAlreadyExists
	}
	g[uid] = struct{}{}
	return nil
}

func (f *fakeApp) GroupRemoveMember(_ context.Context, groupName, uid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeMemberErr != nil {
		return f.removeMemberErr
	}
	g, ok := f.groups[groupName]
	if !ok {
		return constants.ErrGroupNotFound
	}
	if _, in := g[uid]; !in {
		return constants.ErrMemberNotFound
	}
	delete(g, uid)
	return nil
}

func (f *fakeApp) GroupMembers(_ context.Context, groupName string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.membersErr != nil {
		if f.membersFailIfPresent == "" {
			return nil, f.membersErr
		}
		if g := f.groups[groupName]; g != nil {
			if _, in := g[f.membersFailIfPresent]; in {
				return nil, f.membersErr
			}
		}
	}
	g, ok := f.groups[groupName]
	if !ok {
		return nil, constants.ErrGroupNotFound
	}
	out := make([]string, 0, len(g))
	for uid := range g {
		out = append(out, uid)
	}
	return out, nil
}

func (f *fakeApp) GroupContainsMember(_ context.Context, groupName, uid string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.groups[groupName]
	if !ok {
		return false, constants.ErrGroupNotFound
	}
	_, in := g[uid]
	return in, nil
}

func (f *fakeApp) GroupCountMembers(_ context.Context, groupName string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.groups[groupName]
	if !ok {
		return 0, constants.ErrGroupNotFound
	}
	return len(g), nil
}

func (f *fakeApp) GroupBroadcast(_ context.Context, _, groupName, route string, _ interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; !ok {
		return constants.ErrGroupNotFound
	}
	f.broadcasts = append(f.broadcasts, fakeBroadcast{group: groupName, route: route})
	return nil
}

func (f *fakeApp) SendPushToUsers(route string, _ interface{}, uids []string, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := append([]string(nil), uids...)
	f.pushes = append(f.pushes, fakePush{route: route, uids: cp})
	return nil, nil
}

func (f *fakeApp) broadcastCount(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, b := range f.broadcasts {
		if b.route == route {
			n++
		}
	}
	// 有 leftover 成员时，实例房广播改为只推给其余成员。
	if route == "onMessage" || route == "onNewUser" || route == "onMembers" {
		for _, p := range f.pushes {
			if p.route == route {
				n++
			}
		}
	}
	return n
}

type stubSession struct {
	session.Session
	uid  string
	data map[string]interface{}
}

func (s *stubSession) UID() string { return s.uid }
func (s *stubSession) Set(key string, v interface{}) error {
	if s.data == nil {
		s.data = map[string]interface{}{}
	}
	s.data[key] = v
	return nil
}
func (s *stubSession) Get(key string) interface{} {
	if s.data == nil {
		return nil
	}
	return s.data[key]
}
func (s *stubSession) Push(string, interface{}) error    { return nil }
func (s *stubSession) PushToFront(context.Context) error { return nil }
func (s *stubSession) OnClose(func()) error              { return nil }
func (s *stubSession) Kick(context.Context) error      { return nil }

func boundStub(t *testing.T, uid string) (context.Context, *stubSession) {
	t.Helper()
	useDefaultRoomPlayers(t)
	s := &stubSession{uid: uid, data: map[string]interface{}{}}
	return context.WithValue(context.Background(), constants.SessionCtxKey, s), s
}

func TestLookupByRoomIDAndStickyStillWorks(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	ownerCtx, _ := boundStub(t, aliceID)

	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	guestCtx, _ := boundStub(t, bobID)
	look, err := r.Lookup(guestCtx, &LookupReq{RoomID: created.RoomID})
	if err != nil || look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("lookup: %+v err=%v", look, err)
	}

	// 只带 roomId 即可进入（本进程即 owner）。
	ent, err := r.Enter(guestCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || ent.Code != 200 {
		t.Fatalf("enter by roomId: %+v err=%v", ent, err)
	}

	// 带错误 serverId 仍 404，旧 sticky 校验保留。
	otherCtx, _ := boundStub(t, carolID)
	miss, err := r.Enter(otherCtx, &EnterReq{RoomID: created.RoomID, ServerID: "room-11"})
	if err != nil || miss.Code != 404 {
		t.Fatalf("sticky mismatch: %+v err=%v", miss, err)
	}

	okSticky, err := r.Enter(otherCtx, &EnterReq{RoomID: created.RoomID, ServerID: "room-10"})
	if err != nil || okSticky.Code != 200 {
		t.Fatalf("sticky enter: %+v err=%v", okSticky, err)
	}

	missing, err := r.Lookup(guestCtx, &LookupReq{RoomID: "no-such"})
	if err != nil || missing.Code != 404 {
		t.Fatalf("missing lookup: %+v err=%v", missing, err)
	}

	unauth, err := r.Lookup(context.Background(), &LookupReq{RoomID: created.RoomID})
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unauth lookup: %+v err=%v", unauth, err)
	}
}

type nopSessionEntity struct{}

func (nopSessionEntity) Push(string, interface{}) error { return nil }
func (nopSessionEntity) ResponseMID(context.Context, uint, interface{}, ...bool) error {
	return nil
}
func (nopSessionEntity) Close() error               { return nil }
func (nopSessionEntity) Kick(context.Context) error { return nil }
func (nopSessionEntity) RemoteAddr() net.Addr       { return nil }
func (nopSessionEntity) SendRequest(context.Context, string, string, interface{}) (*protos.Response, error) {
	return &protos.Response{}, nil
}

func poolBoundSession(t *testing.T, pool session.SessionPool, uid string) (context.Context, session.Session) {
	t.Helper()
	s := pool.NewSession(nopSessionEntity{}, true)
	if err := s.Bind(context.Background(), uid); err != nil {
		t.Fatal(err)
	}
	return context.WithValue(context.Background(), constants.SessionCtxKey, s), s
}

func poolBound(t *testing.T, pool session.SessionPool, uid string) (context.Context, session.Session) {
	t.Helper()
	useDefaultRoomPlayers(t)
	return poolBoundSession(t, pool, uid)
}

func TestSuccessfulKickClearsTargetSessionBind(t *testing.T) {
	prev := session.DefaultSessionPool
	pool := session.NewSessionPool()
	session.DefaultSessionPool = pool
	t.Cleanup(func() { session.DefaultSessionPool = prev })

	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	ownerCtx, ownerSess := poolBound(t, pool, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := poolBound(t, pool, bobID)
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}
	if got := bobSess.Get(SessionInstRoomID); got != created.RoomID {
		t.Fatalf("bob should be bound before kick, got %v", got)
	}

	kicked, err := r.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err != nil || kicked.Code != 200 {
		t.Fatalf("owner kick: %+v err=%v", kicked, err)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || in {
		t.Fatalf("bob should leave group in=%v err=%v", in, err)
	}
	if got := sessionInstRoomID(bobSess); got != "" {
		t.Fatalf("successful kick must clear target SessionInstRoomID, got %q", got)
	}
	if got := sessionInstRoomID(ownerSess); got != created.RoomID {
		t.Fatalf("successful kick must keep kicker bind, got %q", got)
	}
}

type stubTargetClearer struct {
	pool session.SessionPool
	err  error
}

func (s stubTargetClearer) ClearTargetInstanceBind(ctx context.Context, uid, roomID string) error {
	if s.err != nil {
		return s.err
	}
	if s.pool == nil {
		return nil
	}
	sess := s.pool.GetSessionByUID(uid)
	if sess == nil {
		return nil
	}
	return clearTargetSessionBind(ctx, sess, roomID)
}

func TestSuccessfulKickClearsClusterFrontendSessionSnapshot(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	frontend := session.NewSessionPool()
	r.SetTargetBindClearer(stubTargetClearer{pool: frontend})

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, _ := boundStub(t, bobID)
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	frontBob := frontend.NewSession(nopSessionEntity{}, true)
	if err := frontBob.Bind(context.Background(), bobID); err != nil {
		t.Fatal(err)
	}
	if err := frontBob.Set(SessionInstRoomID, created.RoomID); err != nil {
		t.Fatal(err)
	}
	if err := frontBob.Set(SessionInstServerID, "room-10"); err != nil {
		t.Fatal(err)
	}

	kicked, err := r.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err != nil || kicked.Code != 200 {
		t.Fatalf("owner kick: %+v err=%v", kicked, err)
	}
	if got := sessionInstRoomID(frontBob); got != "" {
		t.Fatalf("successful kick must clear cluster frontend snapshot SessionInstRoomID, got %q", got)
	}
	if got := frontBob.Get(SessionInstServerID); got != "" {
		t.Fatalf("successful kick must clear cluster frontend snapshot SessionInstServerID, got %v", got)
	}
}

func TestKickBindClearFailDoesNotReportSuccess(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetTargetBindClearer(stubTargetClearer{err: errString("clear bind failed")})

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := boundStub(t, bobID)
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	kicked, err := r.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err == nil && (kicked == nil || kicked.Code == 200) {
		t.Fatalf("bind clear failure must not report a successful kick: %+v err=%v", kicked, err)
	}
	if got := bobSess.Get(SessionInstRoomID); got != created.RoomID {
		t.Fatalf("failed bind clear must leave target appearing bound, got %v", got)
	}
	if got := ownerSess.Get(SessionInstRoomID); got != created.RoomID {
		t.Fatalf("failed bind clear must keep kicker bind, got %v", got)
	}
	if app.broadcastCount("onKicked") != 0 {
		t.Fatalf("failed bind clear must not broadcast onKicked, got %d", app.broadcastCount("onKicked"))
	}
}

func TestKickRemovesMemberAndBlocksSay(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	bobCtx, bobSess := boundStub(t, bobID)
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	r.Say(bobCtx, &SayReq{RoomID: created.RoomID, Content: "hello"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("say before kick broadcasts=%d", app.broadcastCount("onMessage"))
	}

	notOwner, err := r.Kick(bobCtx, &KickReq{RoomID: created.RoomID, UID: aliceID})
	if err != nil || notOwner.Code != 403 {
		t.Fatalf("non-owner kick: %+v err=%v", notOwner, err)
	}

	kicked, err := r.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err != nil || kicked.Code != 200 {
		t.Fatalf("owner kick: %+v err=%v", kicked, err)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || in {
		t.Fatalf("bob should leave group in=%v err=%v", in, err)
	}

	r.Say(bobCtx, &SayReq{RoomID: created.RoomID, Content: "after kick"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("kicked say should not broadcast, got %d", app.broadcastCount("onMessage"))
	}

	// 被踢后可再进其他房：会话陈旧标记应被清掉。
	carolCtx, _ := boundStub(t, carolID)
	other, err := r.Create(carolCtx, &CreateReq{})
	if err != nil || other.Code != 200 {
		t.Fatalf("carol create: %+v err=%v", other, err)
	}
	if err := bobSess.Set(SessionInstRoomID, created.RoomID); err != nil {
		t.Fatal(err)
	}
	reenter, err := r.Enter(bobCtx, &EnterReq{RoomID: other.RoomID})
	if err != nil || reenter.Code != 200 {
		t.Fatalf("bob enter other room after kick: %+v err=%v", reenter, err)
	}

	// 人数上限仍生效。
	r2 := New(newFakeApp("room-10"), "connector", nil)
	capUIDs := []string{aliceID}
	for i := 0; i < defaultMaxInstanceMembers; i++ {
		capUIDs = append(capUIDs, extraPlayerID(i))
	}
	useRoomPlayers(t, capUIDs...)
	octx, _ := boundStub(t, aliceID)
	room, err := r2.Create(octx, &CreateReq{})
	if err != nil || room.Code != 200 {
		t.Fatalf("cap create: %+v err=%v", room, err)
	}
	for i := 0; i < defaultMaxInstanceMembers-1; i++ {
		ctx, _ := boundStub(t, extraPlayerID(i))
		ent, err := r2.Enter(ctx, &EnterReq{RoomID: room.RoomID})
		if err != nil || ent.Code != 200 {
			t.Fatalf("fill %d: %+v err=%v", i, ent, err)
		}
	}
	fullCtx, _ := boundStub(t, extraPlayerID(defaultMaxInstanceMembers-1))
	full, err := r2.Enter(fullCtx, &EnterReq{RoomID: room.RoomID})
	if err != nil || full.Code != 403 {
		t.Fatalf("room full: %+v err=%v", full, err)
	}

	// 空房回收：只剩房主时踢人不会回收；房主 exit 后 lookup 404。
	left, err := r.Exit(ownerCtx, &ExitReq{RoomID: created.RoomID})
	if err != nil || left.Code != 200 {
		t.Fatalf("owner exit: %+v err=%v", left, err)
	}
	gone, err := r.Lookup(guestLookupCtx(t), &LookupReq{RoomID: created.RoomID})
	if err != nil || gone.Code != 404 {
		t.Fatalf("reclaimed lookup: %+v err=%v", gone, err)
	}
}

func TestKickRemoveFailDoesNotReportSuccess(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(NewMemoryLocator())

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := boundStub(t, bobID)
	if ent, err := r.Enter(bobCtx, &EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("enter: %+v err=%v", ent, err)
	}

	r.Say(bobCtx, &SayReq{RoomID: created.RoomID, Content: "before failed kick"})
	if app.broadcastCount("onMessage") != 1 {
		t.Fatalf("say before kick broadcasts=%d", app.broadcastCount("onMessage"))
	}

	app.removeMemberErr = errString("group remove failed")
	kicked, err := r.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err == nil && (kicked == nil || kicked.Code == 200) {
		t.Fatalf("failed GroupRemoveMember must not report a successful kick: %+v err=%v", kicked, err)
	}
	in, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || !in {
		t.Fatalf("failed kick should leave target in the instance group in=%v err=%v", in, err)
	}
	if rid := r.uidRoom[bobID]; rid != created.RoomID {
		t.Fatalf("failed kick must keep target uidRoom, got %q", rid)
	}
	if got := bobSess.Get(SessionInstRoomID); got != created.RoomID {
		t.Fatalf("failed kick must keep target session room id, got %v", got)
	}
	if app.broadcastCount("onKicked") != 0 {
		t.Fatalf("failed kick must not broadcast onKicked, got %d", app.broadcastCount("onKicked"))
	}
	r.Say(bobCtx, &SayReq{RoomID: created.RoomID, Content: "still in after failed kick"})
	if app.broadcastCount("onMessage") != 2 {
		t.Fatalf("target still in the group after failed kick should still say, broadcasts=%d", app.broadcastCount("onMessage"))
	}

	app.removeMemberErr = nil
	retry, err := r.Kick(ownerCtx, &KickReq{RoomID: created.RoomID, UID: bobID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("retry kick after groups recover: %+v err=%v", retry, err)
	}
	in, err = app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || in {
		t.Fatalf("successful retry must remove target from the group in=%v err=%v", in, err)
	}
	r.Say(bobCtx, &SayReq{RoomID: created.RoomID, Content: "after successful kick"})
	if app.broadcastCount("onMessage") != 2 {
		t.Fatalf("kicked say should not broadcast, got %d", app.broadcastCount("onMessage"))
	}
}

func guestLookupCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, _ := boundStub(t, lookupGuestID)
	return ctx
}

func TestLookupInstanceAndMembership(t *testing.T) {
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	sid, owner, found, err := r.LookupInstance(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" || owner != aliceID {
		t.Fatalf("lookup instance: sid=%s owner=%s found=%v err=%v", sid, owner, found, err)
	}
	in, err := r.IsInstanceMember(context.Background(), created.RoomID, aliceID)
	if err != nil || !in {
		t.Fatalf("owner member: in=%v err=%v", in, err)
	}
	in, err = r.IsInstanceMember(context.Background(), created.RoomID, bobID)
	if err != nil || in {
		t.Fatalf("bob should not be member: in=%v err=%v", in, err)
	}
}

func TestEnterGroupMembersFailDoesNotLeaveJoinerBound(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, ownerSess := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	joinerCtx, joinerSess := boundStub(t, bobID)
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" || joinerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound room=%v server=%v", joinerSess.Get(SessionInstRoomID), joinerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[bobID]; rid != "" {
		t.Fatalf("failed Enter must not leave joiner uidRoom bound, got %q", rid)
	}
	inJoiner, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), bobID)
	if err != nil || inJoiner {
		t.Fatalf("failed Enter should remove the joiner from the group in=%v err=%v", inJoiner, err)
	}

	if ownerSess.Get(SessionInstRoomID) != created.RoomID {
		t.Fatalf("existing owner must stay bound, got %v", ownerSess.Get(SessionInstRoomID))
	}
	if rid := r.uidRoom[aliceID]; rid != created.RoomID {
		t.Fatalf("existing owner uidRoom must stay, got %q", rid)
	}
	inOwner, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), aliceID)
	if err != nil || !inOwner {
		t.Fatalf("existing owner must stay in the room in=%v err=%v", inOwner, err)
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("failed Enter must not drop a room that other members still occupy")
	}
	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("lookup after failed Enter sid=%q found=%v err=%v", sid, found, err)
	}
	look, err := r.Lookup(guestLookupCtx(t), &LookupReq{RoomID: created.RoomID})
	if err != nil || look.Code != 200 || look.ServerID != "room-10" {
		t.Fatalf("handler lookup after failed Enter: %+v err=%v", look, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	retry, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("joiner retry after unbound failed Enter: %+v err=%v", retry, err)
	}
}

func TestEnterGroupMembersFailRemoveErrorKeepsOwnedRoom(t *testing.T) {
	loc := NewMemoryLocator()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetLocator(loc)

	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	app.membersErr = errString("group members failed")
	app.membersFailIfPresent = bobID
	app.removeMemberErr = errString("group remove failed")
	joinerCtx, joinerSess := boundStub(t, bobID)
	ent, err := r.Enter(joinerCtx, &EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(SessionInstRoomID) != "" || joinerSess.Get(SessionInstServerID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound room=%v server=%v", joinerSess.Get(SessionInstRoomID), joinerSess.Get(SessionInstServerID))
	}
	if rid := r.uidRoom[bobID]; rid != "" {
		t.Fatalf("failed Enter must not leave joiner uidRoom bound, got %q", rid)
	}
	if !r.owned.has(created.RoomID) {
		t.Fatal("failed membership removal must not drop the owner registry")
	}
	sid, found, err := loc.Lookup(context.Background(), created.RoomID)
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("failed membership removal must keep lookup aligned sid=%q found=%v err=%v", sid, found, err)
	}
	inOwner, err := app.GroupContainsMember(context.Background(), InstanceGroup(created.RoomID), aliceID)
	if err != nil || !inOwner {
		t.Fatalf("existing owner must stay when joiner remove fails in=%v err=%v", inOwner, err)
	}
}
