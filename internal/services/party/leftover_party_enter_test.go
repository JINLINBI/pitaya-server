package party

import (
	"context"
	"errors"
	"sync"
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/party"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/JINLINBI/pitaya-server/internal/store"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type partyFakeApp struct {
	id                   string
	mu                   sync.Mutex
	groups               map[string]map[string]struct{}
	membersErr           error
	membersFailIfPresent string
	removeMemberErr      error
	containsErr          error
}

func newPartyFakeApp(id string) *partyFakeApp {
	return &partyFakeApp{id: id, groups: make(map[string]map[string]struct{})}
}

func (f *partyFakeApp) GetServerID() string { return f.id }

func (f *partyFakeApp) GroupCreate(_ context.Context, groupName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; ok {
		return constants.ErrGroupAlreadyExists
	}
	f.groups[groupName] = make(map[string]struct{})
	return nil
}

func (f *partyFakeApp) GroupDelete(_ context.Context, groupName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; !ok {
		return constants.ErrGroupNotFound
	}
	delete(f.groups, groupName)
	return nil
}

func (f *partyFakeApp) GroupAddMember(_ context.Context, groupName, uid string) error {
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

func (f *partyFakeApp) GroupRemoveMember(_ context.Context, groupName, uid string) error {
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

func (f *partyFakeApp) GroupMembers(_ context.Context, groupName string) ([]string, error) {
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

func (f *partyFakeApp) GroupContainsMember(_ context.Context, groupName, uid string) (bool, error) {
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

func (f *partyFakeApp) GroupCountMembers(_ context.Context, groupName string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.groups[groupName]
	if !ok {
		return 0, constants.ErrGroupNotFound
	}
	return len(g), nil
}

func (f *partyFakeApp) GroupBroadcast(_ context.Context, _, groupName, _ string, _ interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupName]; !ok {
		return constants.ErrGroupNotFound
	}
	return nil
}

func (f *partyFakeApp) SendPushToUsers(string, interface{}, []string, string) ([]string, error) {
	return nil, nil
}

type partyStubSession struct {
	session.Session
	uid  string
	data map[string]interface{}
}

func (s *partyStubSession) UID() string { return s.uid }
func (s *partyStubSession) Set(key string, v interface{}) error {
	if s.data == nil {
		s.data = map[string]interface{}{}
	}
	s.data[key] = v
	return nil
}
func (s *partyStubSession) Get(key string) interface{} {
	if s.data == nil {
		return nil
	}
	return s.data[key]
}
func (s *partyStubSession) Push(string, interface{}) error    { return nil }
func (s *partyStubSession) PushToFront(context.Context) error { return nil }
func (s *partyStubSession) OnClose(func()) error              { return nil }

func partyBoundStub(uid string) (context.Context, *partyStubSession) {
	sessionx.SetAccountGateIfNil(sessionx.AllowAllGate{})
	s := &partyStubSession{uid: uid, data: map[string]interface{}{}}
	return context.WithValue(context.Background(), constants.SessionCtxKey, s), s
}

type failingDeleteLocator struct {
	room.Locator
}

func (f failingDeleteLocator) Delete(context.Context, string) error {
	return errors.New("directory delete failed")
}

func setupLocalParty(t *testing.T, rooms *room.Room) *Handler {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	return New(Deps{
		Party:        domain.NewService(st.Parties, nil),
		Rooms:        NewLocalGate(rooms),
		FrontendType: "connector",
	})
}

func setupClusterParty(t *testing.T, groups groupChecker, loc locator) *Handler {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	return New(Deps{
		Party:        domain.NewService(st.Parties, nil),
		Rooms:        NewClusterGate(groups, loc),
		FrontendType: "connector",
	})
}

func TestFailedCreateUnbindLeftoverOwnerCannotPartyEnter(t *testing.T) {
	loc := room.NewMemoryLocator()
	app := newPartyFakeApp("room-10")
	app.membersErr = errors.New("group members failed")
	app.removeMemberErr = errors.New("group remove failed")
	rooms := room.New(app, "connector", nil)
	rooms.SetLocator(failingDeleteLocator{Locator: loc})
	h := setupLocalParty(t, rooms)

	ownerCtx, ownerSess := partyBoundStub("alice")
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
	_, owner, found, err := loc.GetOwned(context.Background(), roomID)
	if err != nil || !found || owner != "alice" {
		t.Fatalf("kept leftover room must still name the creator as directory owner owner=%q found=%v err=%v", owner, found, err)
	}
	in, err := rooms.IsInstanceMember(context.Background(), roomID, "alice")
	if err != nil || !in {
		t.Fatalf("forced remove failure should leave leftover creator membership in=%v err=%v", in, err)
	}

	if pty, err := h.Create(ownerCtx); err != nil || pty.Code != 200 {
		t.Fatalf("create party: %+v err=%v", pty, err)
	}

	app.membersErr = nil
	app.removeMemberErr = nil
	ent, err := h.Enter(ownerCtx, &EnterReq{RoomID: roomID})
	if err != nil || ent == nil || ent.Code == 200 {
		t.Fatalf("unbound leftover creator must not party.enter after failed Create: %+v err=%v", ent, err)
	}
	got, err := h.Get(ownerCtx)
	if err != nil || got.Code != 200 || got.RoomID != "" {
		t.Fatalf("refused leftover party.enter must not bind the party to the room: %+v err=%v", got, err)
	}

	retry, err := rooms.Enter(ownerCtx, &room.EnterReq{RoomID: roomID})
	if err != nil || retry.Code != 200 {
		t.Fatalf("creator retry enter after leftover failed Create: %+v err=%v", retry, err)
	}
	if ownerSess.Get(room.SessionInstRoomID) != roomID {
		t.Fatalf("successful enter must restore owner bind, got %v", ownerSess.Get(room.SessionInstRoomID))
	}
	okEnter, err := h.Enter(ownerCtx, &EnterReq{RoomID: roomID})
	if err != nil || okEnter.Code != 200 {
		t.Fatalf("successfully entered bound owner must still party.enter: %+v err=%v", okEnter, err)
	}
}

func TestRecoveredBoundOwnerCanPartyEnterWithoutUIDRoom(t *testing.T) {
	app := newPartyFakeApp("room-10")
	loc := room.NewMemoryLocator()
	r1 := room.New(app, "connector", nil)
	r1.SetLocator(loc)

	ownerCtx, ownerSess := partyBoundStub("alice")
	created, err := r1.Create(ownerCtx, &room.CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}

	r2 := room.New(app, "connector", nil)
	r2.SetLocator(loc)
	if err := r2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ownerSess.Get(room.SessionInstRoomID) != created.RoomID {
		t.Fatalf("frontend session should still bind the room, got %v", ownerSess.Get(room.SessionInstRoomID))
	}

	h := setupLocalParty(t, r2)
	if pty, err := h.Create(ownerCtx); err != nil || pty.Code != 200 {
		t.Fatalf("create party: %+v err=%v", pty, err)
	}
	ent, err := h.Enter(ownerCtx, &EnterReq{RoomID: created.RoomID})
	if err != nil || ent.Code != 200 || ent.RoomID != created.RoomID {
		t.Fatalf("bound owner must still party.enter after recover: %+v err=%v", ent, err)
	}
}

func TestClusterLeftoverOwnerWithoutBindCannotPartyEnter(t *testing.T) {
	loc := room.NewMemoryLocator()
	if err := loc.PutOwned(context.Background(), "room-1", "room-10", "alice"); err != nil {
		t.Fatal(err)
	}
	app := newPartyFakeApp("account-1")
	if err := app.GroupCreate(context.Background(), room.InstanceGroup("room-1")); err != nil {
		t.Fatal(err)
	}
	if err := app.GroupAddMember(context.Background(), room.InstanceGroup("room-1"), "alice"); err != nil {
		t.Fatal(err)
	}
	h := setupClusterParty(t, app, loc)

	aliceCtx, aliceSess := partyBoundStub("alice")
	if pty, err := h.Create(aliceCtx); err != nil || pty.Code != 200 {
		t.Fatalf("create party: %+v err=%v", pty, err)
	}
	ent, err := h.Enter(aliceCtx, &EnterReq{RoomID: "room-1"})
	if err != nil || ent == nil || ent.Code == 200 {
		t.Fatalf("cluster leftover owner without session bind must not party.enter: %+v err=%v", ent, err)
	}

	_ = aliceSess.Set(room.SessionInstRoomID, "room-1")
	okEnter, err := h.Enter(aliceCtx, &EnterReq{RoomID: "room-1"})
	if err != nil || okEnter.Code != 200 {
		t.Fatalf("bound cluster owner must still party.enter: %+v err=%v", okEnter, err)
	}
}
