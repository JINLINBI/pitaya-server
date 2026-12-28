package roominvite

import (
	"context"
	"errors"
	"sync"
	"testing"

	friendsdomain "github.com/JINLINBI/pitaya-server/internal/domain/friends"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/roominvite"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/JINLINBI/pitaya-server/internal/store"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type inviteFakeApp struct {
	id                   string
	mu                   sync.Mutex
	groups               map[string]map[string]struct{}
	membersErr           error
	membersFailIfPresent string
	removeMemberErr      error
	containsErr          error
}

func newInviteFakeApp(id string) *inviteFakeApp {
	return &inviteFakeApp{id: id, groups: make(map[string]map[string]struct{})}
}

func (f *inviteFakeApp) GetServerID() string { return f.id }

func (f *inviteFakeApp) GroupCreate(_ context.Context, groupName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; ok {
		return constants.ErrGroupAlreadyExists
	}
	f.groups[groupName] = make(map[string]struct{})
	return nil
}

func (f *inviteFakeApp) GroupDelete(_ context.Context, groupName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; !ok {
		return constants.ErrGroupNotFound
	}
	delete(f.groups, groupName)
	return nil
}

func (f *inviteFakeApp) GroupAddMember(_ context.Context, groupName, uid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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

func (f *inviteFakeApp) GroupRemoveMember(_ context.Context, groupName, uid string) error {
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

func (f *inviteFakeApp) GroupMembers(_ context.Context, groupName string) ([]string, error) {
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

func (f *inviteFakeApp) GroupContainsMember(_ context.Context, groupName, uid string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.containsErr != nil {
		return false, f.containsErr
	}
	g, ok := f.groups[groupName]
	if !ok {
		return false, constants.ErrGroupNotFound
	}
	_, in := g[uid]
	return in, nil
}

func (f *inviteFakeApp) GroupCountMembers(_ context.Context, groupName string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.groups[groupName]
	if !ok {
		return 0, constants.ErrGroupNotFound
	}
	return len(g), nil
}

func (f *inviteFakeApp) GroupBroadcast(_ context.Context, _, groupName, _ string, _ interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; !ok {
		return constants.ErrGroupNotFound
	}
	return nil
}

func (f *inviteFakeApp) SendPushToUsers(string, interface{}, []string, string) ([]string, error) {
	return nil, nil
}

type inviteStubSession struct {
	session.Session
	uid  string
	data map[string]interface{}
}

func (s *inviteStubSession) UID() string { return s.uid }
func (s *inviteStubSession) Set(key string, v interface{}) error {
	if s.data == nil {
		s.data = map[string]interface{}{}
	}
	s.data[key] = v
	return nil
}
func (s *inviteStubSession) Get(key string) interface{} {
	if s.data == nil {
		return nil
	}
	return s.data[key]
}
func (s *inviteStubSession) Push(string, interface{}) error    { return nil }
func (s *inviteStubSession) PushToFront(context.Context) error { return nil }
func (s *inviteStubSession) OnClose(func()) error              { return nil }

func inviteBoundStub(uid string) (context.Context, *inviteStubSession) {
	sessionx.SetAccountGateIfNil(sessionx.AllowAllGate{})
	s := &inviteStubSession{uid: uid, data: map[string]interface{}{}}
	return context.WithValue(context.Background(), constants.SessionCtxKey, s), s
}

type failingDeleteLocator struct {
	room.Locator
}

func (f failingDeleteLocator) Delete(context.Context, string) error {
	return errors.New("directory delete failed")
}

func setupLocalInvite(t *testing.T, rooms *room.Room) (*Handler, *friendsdomain.Service) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	fr := friendsdomain.NewService(st.Friends, nil)
	h := New(Deps{
		Invites:      domain.NewService(st.RoomInvites, fr),
		Rooms:        NewLocalGate(rooms),
		FrontendType: "connector",
	})
	return h, fr
}

func setupClusterInvite(t *testing.T, groups groupChecker, loc locator) (*Handler, *friendsdomain.Service) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	fr := friendsdomain.NewService(st.Friends, nil)
	h := New(Deps{
		Invites:      domain.NewService(st.RoomInvites, fr),
		Rooms:        NewClusterGate(groups, loc),
		FrontendType: "connector",
	})
	return h, fr
}

func TestFailedEnterUnbindLeftoverMemberCannotInvite(t *testing.T) {
	app := newInviteFakeApp("room-10")
	rooms := room.New(app, "connector", nil)
	h, fr := setupLocalInvite(t, rooms)
	befriendHandler(t, fr, "bob", "carol")

	ownerCtx, ownerSess := inviteBoundStub("alice")
	created, err := rooms.Create(ownerCtx, &room.CreateReq{})
	if err != nil || created.Code != 200 || created.RoomID == "" {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	app.membersErr = errors.New("group members failed")
	app.membersFailIfPresent = "bob"
	app.removeMemberErr = errors.New("group remove failed")
	joinerCtx, joinerSess := inviteBoundStub("bob")
	ent, err := rooms.Enter(joinerCtx, &room.EnterReq{RoomID: created.RoomID})
	if err == nil {
		t.Fatalf("enter should fail when GroupMembers fails after add: %+v", ent)
	}
	if joinerSess.Get(room.SessionInstRoomID) != "" {
		t.Fatalf("failed Enter must not leave joiner session bound, got %v", joinerSess.Get(room.SessionInstRoomID))
	}
	in, err := rooms.IsInstanceMember(context.Background(), created.RoomID, "bob")
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.membersFailIfPresent = ""
	app.removeMemberErr = nil
	inv, err := h.Invite(joinerCtx, &InviteReq{RoomID: created.RoomID, UID: "carol"})
	if err != nil || inv.Code != 403 {
		t.Fatalf("unbound leftover joiner must not invite after failed Enter: %+v err=%v", inv, err)
	}

	ownerInv, err := h.Invite(ownerCtx, &InviteReq{RoomID: created.RoomID, UID: "carol"})
	if err != nil || ownerInv.Code != 403 || ownerInv.Msg != "not friends" {
		t.Fatalf("bound owner invite of stranger should stay a friends check: %+v err=%v", ownerInv, err)
	}
	befriendHandler(t, fr, "alice", "carol")
	ownerInv, err = h.Invite(ownerCtx, &InviteReq{RoomID: created.RoomID, UID: "carol"})
	if err != nil || ownerInv.Code != 200 {
		t.Fatalf("bound owner must still invite after leftover Enter rollback: %+v err=%v", ownerInv, err)
	}
	if ownerSess.Get(room.SessionInstRoomID) != created.RoomID {
		t.Fatalf("existing owner must stay bound, got %v", ownerSess.Get(room.SessionInstRoomID))
	}

	retry, err := rooms.Enter(joinerCtx, &room.EnterReq{RoomID: created.RoomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("joiner retry after leftover failed Enter: %+v err=%v", retry, err)
	}
	retryInv, err := h.Invite(joinerCtx, &InviteReq{RoomID: created.RoomID, UID: "carol"})
	if err != nil || retryInv.Code != 200 {
		t.Fatalf("successful re-enter must restore invite: %+v err=%v", retryInv, err)
	}
}

func TestFailedCreateUnbindLeftoverOwnerCannotInvite(t *testing.T) {
	loc := room.NewMemoryLocator()
	app := newInviteFakeApp("room-10")
	app.membersErr = errors.New("group members failed")
	app.removeMemberErr = errors.New("group remove failed")
	rooms := room.New(app, "connector", nil)
	rooms.SetLocator(failingDeleteLocator{Locator: loc})
	h, fr := setupLocalInvite(t, rooms)
	befriendHandler(t, fr, "alice", "carol")

	ownerCtx, ownerSess := inviteBoundStub("alice")
	created, err := rooms.Create(ownerCtx, &room.CreateReq{})
	if err == nil {
		t.Fatalf("create should fail when GroupMembers fails after add: %+v", created)
	}
	if ownerSess.Get(room.SessionInstRoomID) != "" {
		t.Fatalf("failed Create must not leave creator session bound, got %v", ownerSess.Get(room.SessionInstRoomID))
	}

	items, err := loc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("failed rollback delete should leave the directory key, got %d", len(items))
	}
	roomID := items[0].RoomID
	in, err := rooms.IsInstanceMember(context.Background(), roomID, "alice")
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover creator membership in=%v err=%v", in, err)
	}

	app.membersErr = nil
	app.removeMemberErr = nil
	inv, err := h.Invite(ownerCtx, &InviteReq{RoomID: roomID, UID: "carol"})
	if err != nil || inv.Code != 403 {
		t.Fatalf("unbound leftover creator must not invite after failed Create: %+v err=%v", inv, err)
	}

	retry, err := rooms.Enter(ownerCtx, &room.EnterReq{RoomID: roomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("creator retry enter after leftover failed Create: %+v err=%v", retry, err)
	}
	retryInv, err := h.Invite(ownerCtx, &InviteReq{RoomID: roomID, UID: "carol"})
	if err != nil || retryInv.Code != 200 {
		t.Fatalf("successful enter of kept room must restore invite: %+v err=%v", retryInv, err)
	}
}

func TestClusterLeftoverGroupMemberWithoutBindCannotInvite(t *testing.T) {
	app := newInviteFakeApp("account-1")
	loc := room.NewMemoryLocator()
	if err := loc.PutOwned(context.Background(), "room-1", "room-10", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := app.GroupCreate(context.Background(), room.InstanceGroup("room-1")); err != nil {
		t.Fatal(err)
	}
	if err := app.GroupAddMember(context.Background(), room.InstanceGroup("room-1"), "alice"); err != nil {
		t.Fatal(err)
	}
	if err := app.GroupAddMember(context.Background(), room.InstanceGroup("room-1"), "bob"); err != nil {
		t.Fatal(err)
	}
	h, fr := setupClusterInvite(t, app, loc)
	befriendHandler(t, fr, "bob", "carol")
	befriendHandler(t, fr, "alice", "carol")

	bobCtx, _ := inviteBoundStub("bob")
	in, err := app.GroupContainsMember(context.Background(), room.InstanceGroup("room-1"), "bob")
	if err != nil || !in {
		t.Fatalf("cluster leftover member should still be in Groups in=%v err=%v", in, err)
	}
	inv, err := h.Invite(bobCtx, &InviteReq{RoomID: "room-1", UID: "carol"})
	if err != nil || inv.Code != 403 {
		t.Fatalf("cluster leftover member without session bind must not invite: %+v err=%v", inv, err)
	}

	aliceCtx, aliceSess := inviteBoundStub("alice")
	_ = aliceSess.Set(room.SessionInstRoomID, "room-1")
	ownerInv, err := h.Invite(aliceCtx, &InviteReq{RoomID: "room-1", UID: "carol"})
	if err != nil || ownerInv.Code != 200 {
		t.Fatalf("bound cluster owner must still invite: %+v err=%v", ownerInv, err)
	}
}

func TestRecoveredBoundMemberCanInviteWithoutUIDRoom(t *testing.T) {
	app := newInviteFakeApp("room-10")
	loc := room.NewMemoryLocator()
	r1 := room.New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, ownerSess := inviteBoundStub("alice")
	created, err := r1.Create(ownerCtx, &room.CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bobSess := inviteBoundStub("bob")
	if ent, err := r1.Enter(bobCtx, &room.EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}

	r2 := room.New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ownerSess.Get(room.SessionInstRoomID) != created.RoomID || bobSess.Get(room.SessionInstRoomID) != created.RoomID {
		t.Fatalf("frontend sessions should still bind the room owner=%v bob=%v", ownerSess.Get(room.SessionInstRoomID), bobSess.Get(room.SessionInstRoomID))
	}

	h, fr := setupLocalInvite(t, r2)
	befriendHandler(t, fr, "alice", "carol")
	befriendHandler(t, fr, "bob", "dave")
	ownerInv, err := h.Invite(ownerCtx, &InviteReq{RoomID: created.RoomID, UID: "carol"})
	if err != nil || ownerInv.Code != 200 {
		t.Fatalf("bound owner must still invite after recover: %+v err=%v", ownerInv, err)
	}
	bobInv, err := h.Invite(bobCtx, &InviteReq{RoomID: created.RoomID, UID: "dave"})
	if err != nil || bobInv.Code != 200 {
		t.Fatalf("bound member must still invite after recover: %+v err=%v", bobInv, err)
	}
}
