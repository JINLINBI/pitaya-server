package room

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/golang/protobuf/proto"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// recordingClearer 模拟 connector 上的目标会话，并记录清绑定次数。
type recordingClearer struct {
	target session.Session
	err    error
	calls  int
}

func (c *recordingClearer) ClearTargetInstanceBind(_ context.Context, _, roomID string) error {
	c.calls++
	if c.err != nil {
		return c.err
	}
	return ClearFrontendInstanceBind(c.target, roomID)
}

type kickFixture struct {
	app      *fakeApp
	room     *Room
	roomID   string
	ownerCtx context.Context
	bobCtx   context.Context
	bob      *stubSession
	clearer  *recordingClearer
}

func newKickFixture(t *testing.T) *kickFixture {
	t.Helper()
	app := newFakeApp("room-10")
	r := New(app, "connector", nil)
	r.SetFrontendSessions(session.NewSessionPool())
	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	bobCtx, bob := boundStub(t, bobID)
	clearer := &recordingClearer{target: bob}
	r.SetTargetBindClearer(clearer)
	f := &kickFixture{app: app, room: r, roomID: created.RoomID, ownerCtx: ownerCtx, bobCtx: bobCtx, bob: bob, clearer: clearer}
	f.enterBob(t)
	return f
}

func (f *kickFixture) enterBob(t *testing.T) {
	t.Helper()
	if ent, err := f.room.Enter(f.bobCtx, &EnterReq{RoomID: f.roomID}); err != nil || ent.Code != 200 {
		t.Fatalf("bob enter: %+v err=%v", ent, err)
	}
}

func (f *kickFixture) kick(uid string) (*JoinResponse, error) {
	return f.room.Kick(f.ownerCtx, &KickReq{RoomID: f.roomID, UID: uid})
}

func (f *kickFixture) wantKick(t *testing.T, uid string, code int) {
	t.Helper()
	resp, err := f.kick(uid)
	if err != nil || resp.Code != code {
		t.Fatalf("kick %s: want %d, got %+v err=%v", uid, code, resp, err)
	}
}

func (f *kickFixture) wantOnKicked(t *testing.T, n int) {
	t.Helper()
	target := 0
	for _, p := range f.app.pushes {
		if p.route == "onKicked" && slices.Contains(p.uids, bobID) {
			target++
		}
	}
	if room := f.app.broadcastCount("onKicked"); target != n || room != n {
		t.Fatalf("onKicked: want %d each, target=%d room=%d", n, target, room)
	}
}

func TestKickRetryFinishesAfterBindClearFailure(t *testing.T) {
	f := newKickFixture(t)
	f.clearer.err = errors.New("clear bind failed")
	if _, err := f.kick(bobID); err == nil {
		t.Fatal("bind clear failure should fail the kick")
	}
	if _, err := f.kick(bobID); err == nil {
		t.Fatal("retry should still fail while bind clear fails")
	}
	f.wantKick(t, carolID, 404)
	f.wantOnKicked(t, 0)

	f.clearer.err = nil
	f.wantKick(t, bobID, 200)
	if got := sessionInstRoomID(f.bob); got != "" {
		t.Fatalf("retry should clear target bind, got %q", got)
	}
	f.wantOnKicked(t, 1)
	if got := f.app.broadcastCount("onMembers"); got != 1 {
		t.Fatalf("onMembers broadcasts=%d", got)
	}
	f.wantKick(t, bobID, 404)
	f.wantOnKicked(t, 1)
}

func TestKickRetryFinishesAfterGroupMembersFailure(t *testing.T) {
	f := newKickFixture(t)
	f.app.membersErr = errors.New("members failed")
	if _, err := f.kick(bobID); err == nil {
		t.Fatal("GroupMembers failure should fail the kick")
	}
	if _, err := f.kick(bobID); err == nil {
		t.Fatal("retry should still fail while GroupMembers fails")
	}
	f.wantKick(t, carolID, 404)
	f.wantOnKicked(t, 0)

	f.app.membersErr = nil
	f.wantKick(t, bobID, 200)
	if f.clearer.calls != 1 {
		t.Fatalf("retry should not clear the bind again, calls=%d", f.clearer.calls)
	}
	f.wantOnKicked(t, 1)
	f.wantKick(t, bobID, 404)
	f.wantOnKicked(t, 1)
}

func TestKickRetryKeepsReenteredTarget(t *testing.T) {
	for _, stage := range []string{"bind", "members"} {
		t.Run(stage, func(t *testing.T) {
			f := newKickFixture(t)
			if stage == "bind" {
				f.clearer.err = errors.New("clear bind failed")
			} else {
				f.app.membersErr = errors.New("members failed")
			}
			if _, err := f.kick(bobID); err == nil {
				t.Fatal("kick should fail")
			}
			f.clearer.err, f.app.membersErr = nil, nil
			f.enterBob(t)

			f.wantKick(t, bobID, 409)
			if in, _ := f.app.GroupContainsMember(context.Background(), InstanceGroup(f.roomID), bobID); !in {
				t.Fatal("re-entered target should stay in the group")
			}
			if got := sessionInstRoomID(f.bob); got != f.roomID {
				t.Fatalf("re-entered target should keep the new bind, got %q", got)
			}
			f.wantOnKicked(t, 0)

			f.wantKick(t, bobID, 200)
			if got := sessionInstRoomID(f.bob); got != "" {
				t.Fatalf("new kick should clear the bind, got %q", got)
			}
			f.wantOnKicked(t, 1)
		})
	}
}

func TestKickRetryAfterReentryAndExitIsNotFound(t *testing.T) {
	f := newKickFixture(t)
	f.clearer.err = errors.New("clear bind failed")
	if _, err := f.kick(bobID); err == nil {
		t.Fatal("kick should fail")
	}
	f.clearer.err = nil
	f.enterBob(t)
	if resp, err := f.room.Exit(f.bobCtx, &ExitReq{RoomID: f.roomID}); err != nil || resp.Code != 200 {
		t.Fatalf("exit: %+v err=%v", resp, err)
	}
	f.wantKick(t, bobID, 404)
	f.wantOnKicked(t, 0)
}

func TestKickRetryAfterFailedReentryStillFinishes(t *testing.T) {
	f := newKickFixture(t)
	f.clearer.err = errors.New("clear bind failed")
	if _, err := f.kick(bobID); err == nil {
		t.Fatal("kick should fail")
	}
	f.clearer.err = nil
	f.app.membersErr = errors.New("members failed")
	f.app.membersFailIfPresent = bobID
	if _, err := f.room.Enter(f.bobCtx, &EnterReq{RoomID: f.roomID}); err == nil {
		t.Fatal("re-entry should fail")
	}
	f.app.membersErr = nil
	f.wantKick(t, bobID, 200)
	f.wantOnKicked(t, 1)
}

func TestPendingKicksAreCappedPerRoom(t *testing.T) {
	f := newKickFixture(t)
	f.app.membersErr = errors.New("members failed")
	if _, err := f.kick(bobID); err == nil {
		t.Fatal("kick should fail")
	}
	f.app.membersErr = nil

	limit := f.room.maxInstanceMembers()
	extra := make([]string, limit)
	for i := range limit {
		extra[i] = extraPlayerID(i)
	}
	useRoomPlayers(t, extra...)
	var uids []string
	for _, uid := range extra {
		ctx, _ := boundStub(t, uid)
		if ent, err := f.room.Enter(ctx, &EnterReq{RoomID: f.roomID}); err != nil || ent.Code != 200 {
			t.Fatalf("%s enter: %+v err=%v", uid, ent, err)
		}
		f.clearer.err = errors.New("clear bind failed")
		if _, err := f.kick(uid); err == nil {
			t.Fatalf("kick %s should fail", uid)
		}
		uids = append(uids, uid)
	}
	if got := len(f.room.owned.rooms[f.roomID].pendingKicks); got != limit {
		t.Fatalf("pending kicks=%d, want %d", got, limit)
	}

	f.clearer.err = nil
	f.wantKick(t, bobID, 404)
	for _, uid := range uids {
		f.wantKick(t, uid, 200)
	}
}

type fakeFrontendRPC struct {
	servers map[string]*cluster.Server
	listErr error
	rpcErr  map[string]error
	replies map[string]*sessionpb.ClearInstBindResp
	typ     string
	called  []string
	t       *testing.T
}

func newFakeFrontendRPC(t *testing.T, ids ...string) *fakeFrontendRPC {
	f := &fakeFrontendRPC{
		servers: map[string]*cluster.Server{},
		rpcErr:  map[string]error{},
		replies: map[string]*sessionpb.ClearInstBindResp{},
		t:       t,
	}
	for _, id := range ids {
		f.servers[id] = &cluster.Server{ID: id, Type: "connector"}
	}
	return f
}

func (f *fakeFrontendRPC) GetServersByType(typ string) (map[string]*cluster.Server, error) {
	f.typ = typ
	return f.servers, f.listErr
}

func (f *fakeFrontendRPC) RPCTo(_ context.Context, serverID, route string, reply, arg proto.Message) error {
	f.called = append(f.called, serverID)
	req := arg.(*sessionpb.ClearInstBindReq)
	if route != "connector.session.clearinstbind" || req.Uid != bobID || strings.TrimSpace(req.RoomId) != "room-1" {
		f.t.Errorf("unexpected rpc %s %+v", route, req)
	}
	if err := f.rpcErr[serverID]; err != nil {
		return err
	}
	out := reply.(*sessionpb.ClearInstBindResp)
	out.Code, out.Msg = 200, "ok"
	if r := f.replies[serverID]; r != nil {
		out.Code, out.Msg = r.Code, r.Msg
	}
	return nil
}

func (f *fakeFrontendRPC) clear(uid, roomID string) error {
	c := &clusterTargetBindClearer{app: f, frontendType: "connector"}
	return c.ClearTargetInstanceBind(context.Background(), uid, roomID)
}

func (f *fakeFrontendRPC) wantCalled(t *testing.T, ids ...string) {
	t.Helper()
	slices.Sort(f.called)
	if !slices.Equal(f.called, ids) {
		t.Fatalf("called %v, want %v", f.called, ids)
	}
}

func TestClusterTargetBindClearerCallsEveryConnector(t *testing.T) {
	f := newFakeFrontendRPC(t, "c1", "c2")
	f.servers["nil"] = nil
	f.servers["empty"] = &cluster.Server{}
	if err := f.clear(" "+bobID+" ", " room-1 "); err != nil {
		t.Fatal(err)
	}
	if f.typ != "connector" {
		t.Fatalf("frontend type %q", f.typ)
	}
	f.wantCalled(t, "c1", "c2")
}

func TestClusterTargetBindClearerContinuesAfterErrors(t *testing.T) {
	down := errors.New("rpc down")
	f := newFakeFrontendRPC(t, "c1", "c2", "c3")
	f.rpcErr["c1"] = down
	f.replies["c2"] = &sessionpb.ClearInstBindResp{Code: 503, Msg: "session pool missing"}
	f.replies["c3"] = &sessionpb.ClearInstBindResp{Code: 500}
	err := f.clear(bobID, "room-1")
	if !errors.Is(err, down) {
		t.Fatalf("want rpc error, got %v", err)
	}
	for _, msg := range []string{"session pool missing", "clear instance bind failed"} {
		if !strings.Contains(err.Error(), msg) {
			t.Fatalf("error %q should include %q", err, msg)
		}
	}
	f.wantCalled(t, "c1", "c2", "c3")
}

func TestClusterTargetBindClearerRejectsMissingInputs(t *testing.T) {
	var nilClearer *clusterTargetBindClearer
	if err := nilClearer.ClearTargetInstanceBind(context.Background(), bobID, "room-1"); err == nil {
		t.Fatal("nil clearer should fail")
	}
	f := newFakeFrontendRPC(t, "c1")
	if f.clear("", "room-1") == nil || f.clear(bobID, " ") == nil {
		t.Fatal("empty uid or roomId should fail")
	}
	f.wantCalled(t)

	if err := newFakeFrontendRPC(t).clear(bobID, "room-1"); err == nil {
		t.Fatal("no connectors should fail")
	}
	listErr := errors.New("discovery down")
	f.listErr = listErr
	if err := f.clear(bobID, "room-1"); !errors.Is(err, listErr) {
		t.Fatalf("want discovery error, got %v", err)
	}
	c := NewClusterTargetBindClearer(nil, "").(*clusterTargetBindClearer)
	if c.frontendType != "connector" {
		t.Fatalf("default frontend type %q", c.frontendType)
	}
}
