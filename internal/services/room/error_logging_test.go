package room

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/JINLINBI/pitaya-server/internal/obs"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// syncLogBuffer 可被后台 goroutine 安全写入的日志缓冲。
type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func captureRoomLogs(t *testing.T) *syncLogBuffer {
	t.Helper()
	buf := &syncLogBuffer{}
	prev := log.Writer()
	log.SetOutput(buf)
	restoreObs := obs.SwapEventLogger(slog.New(slog.NewJSONHandler(buf, nil)))
	t.Cleanup(func() {
		restoreObs()
		log.SetOutput(prev)
	})
	return buf
}

func requireLogged(t *testing.T, logs *syncLogBuffer, parts ...string) {
	t.Helper()
	got := logs.String()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Fatalf("log should contain %q, got %q", p, got)
		}
	}
}

func requireNoLogs(t *testing.T, logs *syncLogBuffer) {
	t.Helper()
	if got := logs.String(); got != "" {
		t.Fatalf("expected no logs, got %q", got)
	}
}

type groupErrApp struct {
	*fakeApp
	createErr error
	deleteErr error
}

func (a *groupErrApp) GroupCreate(ctx context.Context, group string) error {
	if a.createErr != nil {
		return a.createErr
	}
	return a.fakeApp.GroupCreate(ctx, group)
}

func (a *groupErrApp) GroupDelete(ctx context.Context, group string) error {
	if a.deleteErr != nil {
		return a.deleteErr
	}
	return a.fakeApp.GroupDelete(ctx, group)
}

type getErrLocator struct {
	*MemoryLocator
	err error
}

func (l *getErrLocator) GetOwned(ctx context.Context, roomID string) (string, string, bool, error) {
	if l.err != nil {
		return "", "", false, l.err
	}
	return l.MemoryLocator.GetOwned(ctx, roomID)
}

func lazyRecover(r *Room, roomID string) {
	r.instMu.Lock()
	defer r.instMu.Unlock()
	r.ensureOwned(context.Background(), roomID)
}

func TestEnsureOwnedLogsLookupError(t *testing.T) {
	loc := &getErrLocator{MemoryLocator: NewMemoryLocator()}
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(loc)
	logs := captureRoomLogs(t)

	lazyRecover(r, "missing")
	requireNoLogs(t, logs)

	loc.err = errString("directory get failed")
	lazyRecover(r, "rid-1")
	requireLogged(t, logs, "rid-1", "directory get failed")
}

func TestEnsureOwnedLogsRebindError(t *testing.T) {
	app := &groupErrApp{fakeApp: newFakeApp("room-10"), createErr: errString("group create failed")}
	loc := NewMemoryLocator()
	if err := loc.PutOwned(context.Background(), "rid-1", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	r := New(app, "connector", nil)
	r.SetLocator(loc)
	logs := captureRoomLogs(t)

	lazyRecover(r, "rid-1")
	requireLogged(t, logs, "rid-1", "group create failed")
	if r.owned.has("rid-1") {
		t.Fatal("failed rebind must not own the room")
	}
}

func TestFailedRebindWriteDoesNotOwnRoom(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(base *MemoryLocator) (failing Locator, errText string)
	}{
		{"revocation store", func(base *MemoryLocator) (Locator, string) {
			return &failingRevocationLocator{MemoryLocator: base, fail: true}, "directory write failed"
		}},
		{"plain locator", func(base *MemoryLocator) (Locator, string) {
			return &failingKeepAlivePutLocator{Locator: base}, "directory keepalive put failed"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := NewMemoryLocator()
			if err := base.putRevokedBinds(ctx, "rid-1", "room-10", aliceID, bindRevocations{revoked: []string{bobID}, pendingExit: []string{bobID}}); err != nil {
				t.Fatal(err)
			}
			failing, errText := tc.setup(base)
			r := New(newFakeApp("room-10"), "connector", nil)
			r.SetLocator(failing)
			logs := captureRoomLogs(t)

			if err := r.Recover(ctx); err == nil {
				t.Fatal("Recover should return the directory write error")
			}
			if r.owned.has("rid-1") {
				t.Fatal("failed Recover write must not own the room")
			}

			guestCtx, _ := boundStub(t, carolID)
			ent, err := r.Enter(guestCtx, &EnterReq{RoomID: "rid-1"})
			if err != nil || ent.Code != 404 {
				t.Fatalf("enter after failed lazy recover: %+v err=%v", ent, err)
			}
			requireLogged(t, logs, "rid-1", errText)
			if r.owned.has("rid-1") {
				t.Fatal("failed lazy recover write must not own the room")
			}

			r.SetLocator(base)
			mustEnterRoom(t, r, guestCtx, "rid-1")
			if r.owned.owner("rid-1") != aliceID || !r.owned.isPendingExit("rid-1", bobID) {
				t.Fatal("retried lazy recover should restore owner and revocations")
			}
		})
	}
}

func TestRepeatedRecoverKeepsExistingRoomOnWriteFailure(t *testing.T) {
	ctx := context.Background()
	loc := &failingRevocationLocator{MemoryLocator: NewMemoryLocator()}
	if err := loc.PutOwned(ctx, "rid-1", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(loc)
	if err := r.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	r.owned.revoke("rid-1", bobID, true)
	if err := r.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	rev, err := loc.revokedBinds(ctx, "rid-1")
	if err != nil || len(rev.pendingExit) != 1 || rev.pendingExit[0] != bobID {
		t.Fatalf("repeated Recover should keep in-memory revocations: %+v err=%v", rev, err)
	}
	loc.fail = true
	if err := r.Recover(ctx); err == nil {
		t.Fatal("Recover should return the directory write error")
	}
	if !r.owned.has("rid-1") || !r.owned.isPendingExit("rid-1", bobID) {
		t.Fatal("failed repeated Recover must keep the already owned room")
	}
}

// leaseStubKV 记录每个键的写入次数，并可注入 Put 失败。
type leaseStubKV struct {
	*stubLocatorKV
	mu     sync.Mutex
	puts   int
	failAt func(n int) bool
	writes map[string]int
}

func (k *leaseStubKV) Put(ctx context.Context, key, val string, opts ...clientv3.OpOption) (*clientv3.PutResponse, error) {
	k.mu.Lock()
	k.puts++
	fail := k.failAt != nil && k.failAt(k.puts)
	if !fail {
		k.writes[key]++
	}
	k.mu.Unlock()
	if fail {
		return nil, errString("etcd put failed")
	}
	return k.stubLocatorKV.Put(ctx, key, val, opts...)
}

func (k *leaseStubKV) written(roomID string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.writes[locatorKey(roomID)]
}

func (k *leaseStubKV) attempts() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.puts
}

// leaseStub 让初始租约 1 失效，之后申请的租约保持存活。
type leaseStub struct {
	clientv3.Lease
	mu           sync.Mutex
	next         int64
	grants       int
	grantErr     error
	keepAliveErr error
}

func (l *leaseStub) Grant(context.Context, int64) (*clientv3.LeaseGrantResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.grants++
	if l.grantErr != nil {
		return nil, l.grantErr
	}
	l.next++
	return &clientv3.LeaseGrantResponse{ID: clientv3.LeaseID(l.next + 1)}, nil
}

func (l *leaseStub) KeepAlive(_ context.Context, id clientv3.LeaseID) (<-chan *clientv3.LeaseKeepAliveResponse, error) {
	ch := make(chan *clientv3.LeaseKeepAliveResponse)
	if id == 1 {
		if l.keepAliveErr != nil {
			return nil, l.keepAliveErr
		}
		close(ch)
	}
	return ch, nil
}

func (l *leaseStub) Close() error { return nil }

func (l *leaseStub) grantCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.grants
}

func startLeaseLoop(t *testing.T, kv *leaseStubKV, lease *leaseStub, rooms ...string) {
	t.Helper()
	kv.stubLocatorKV = newStubLocatorKV()
	kv.writes = make(map[string]int)
	loc := newStubEtcdLocator(t, kv)
	loc.cli.Lease = lease
	for _, id := range rooms {
		loc.owned[id] = `{"serverId":"room-10"}`
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		loc.keepaliveLoop(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("keepaliveLoop did not stop")
		}
	})
}

func waitForLease(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestKeepaliveLoopRetriesPartialReattach(t *testing.T) {
	for _, keepAliveErr := range []error{nil, errString("keepalive halted")} {
		t.Run(fmt.Sprint(keepAliveErr), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := captureRoomLogs(t)
				// 第一次写入成功，第二、三次失败。
				kv := &leaseStubKV{failAt: func(n int) bool { return n == 2 || n == 3 }}
				lease := &leaseStub{keepAliveErr: keepAliveErr}
				startLeaseLoop(t, kv, lease, "a", "b")

				waitForLease(t, "reattach retry", func() bool { return kv.written("a") > 0 && kv.written("b") > 0 })
				if kv.written("a") != 1 || kv.written("b") != 1 {
					t.Fatalf("retry should only rewrite pending keys: a=%d b=%d", kv.written("a"), kv.written("b"))
				}
				if n := lease.grantCount(); n != 1 {
					t.Fatalf("retry should reuse the new lease, grants=%d", n)
				}
				requireLogged(t, logs, "room locator reattach", "etcd put failed")
				if n := strings.Count(logs.String(), "etcd put failed"); n != 1 {
					t.Fatalf("reattach failures should be rate limited, got %d logs: %q", n, logs.String())
				}
				if kv.attempts() != 4 {
					t.Fatalf("put attempts=%d want 4", kv.attempts())
				}
			})
		})
	}
}

func TestKeepaliveLoopRateLimitsRegrantErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := captureRoomLogs(t)
		lease := &leaseStub{grantErr: errString("grant unavailable")}
		startLeaseLoop(t, &leaseStubKV{}, lease, "a")

		time.Sleep(10 * time.Second)
		synctest.Wait()
		if n := lease.grantCount(); n < 5 {
			t.Fatalf("regrant should keep retrying, grants=%d", n)
		}
		requireLogged(t, logs, "room locator lease grant", "grant unavailable")
		if n := strings.Count(logs.String(), "grant unavailable"); n != 1 {
			t.Fatalf("regrant failures should be rate limited, got %d logs: %q", n, logs.String())
		}

		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if n := strings.Count(logs.String(), "grant unavailable"); n < 2 || n > 3 {
			t.Fatalf("regrant failures should be logged about once a minute, got %d logs: %q", n, logs.String())
		}
		requireLogged(t, logs, "suppressed")
	})
}

func TestReclaimAndRollbackLogErrors(t *testing.T) {
	ctx := context.Background()
	ops := map[string]func(r *Room, id string){
		"reclaim":  func(r *Room, id string) { r.reclaimIfEmpty(ctx, id) },
		"rollback": func(r *Room, id string) { r.rollbackCreatedRoom(ctx, id, InstanceGroup(id)) },
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			app := &groupErrApp{fakeApp: newFakeApp("room-10")}
			loc := NewMemoryLocator()
			r := New(app, "connector", nil)
			r.SetLocator(loc)
			id := "rid-1"
			_ = app.GroupCreate(ctx, InstanceGroup(id))
			r.owned.put(id, aliceID)
			_ = loc.PutOwned(ctx, id, "room-10", aliceID)
			logs := captureRoomLogs(t)

			r.SetLocator(&failingDeleteLocator{Locator: loc})
			op(r, id)
			requireLogged(t, logs, name, id, "directory delete failed")
			if !r.owned.has(id) {
				t.Fatal("failed directory delete must keep the room")
			}

			r.SetLocator(loc)
			logs.Reset()
			app.deleteErr = errString("group delete failed")
			op(r, id)
			requireLogged(t, logs, name, InstanceGroup(id), "group delete failed")
			if r.owned.has(id) {
				t.Fatal("room should be dropped after directory delete")
			}

			logs.Reset()
			app.deleteErr = constants.ErrGroupNotFound
			r.owned.put(id, aliceID)
			op(r, id)
			requireNoLogs(t, logs)
		})
	}
}

func TestCreateCapacityLogsGroupDeleteError(t *testing.T) {
	ctx := context.Background()
	app := &groupErrApp{fakeApp: newFakeApp("room-10"), deleteErr: errString("group delete failed")}
	r := New(app, "connector", nil)
	for i := range defaultMaxRoomsPerProcess {
		id := fmt.Sprintf("full-%d", i)
		_ = app.GroupCreate(ctx, InstanceGroup(id))
		_ = app.GroupAddMember(ctx, InstanceGroup(id), "someone")
		r.owned.put(id, "someone")
	}
	logs := captureRoomLogs(t)
	ownerCtx, _ := boundStub(t, aliceID)
	created, err := r.Create(ownerCtx, &CreateReq{})
	if err != nil || created.Code != 503 {
		t.Fatalf("create at capacity: %+v err=%v", created, err)
	}
	requireLogged(t, logs, "group delete failed")
}

func TestFrontendDisconnectLogsUnexpectedGroupErrors(t *testing.T) {
	app := newFakeApp("room-10")
	_, s := boundStub(t, aliceID)
	_ = s.Set(SessionInstRoomID, "rid-1")
	_ = s.Set(SessionInstLeaveRoomID, "rid-2")
	logs := captureRoomLogs(t)

	for _, expected := range []error{constants.ErrMemberNotFound, constants.ErrGroupNotFound} {
		app.removeMemberErr = expected
		removeFrontendSessionGroups(app, s)
		requireNoLogs(t, logs)
	}

	app.removeMemberErr = errString("remove member failed")
	removeFrontendSessionGroups(app, s)
	requireLogged(t, logs, aliceID, LobbyGroup, InstanceGroup("rid-1"), InstanceGroup("rid-2"), "remove member failed")
}

func TestInitLogsLobbyCreateError(t *testing.T) {
	app := &groupErrApp{fakeApp: newFakeApp("room-10")}
	r := New(app, "connector", nil)
	logs := captureRoomLogs(t)

	r.Init()
	r.Init()
	requireNoLogs(t, logs)

	app.createErr = errString("lobby create failed")
	r.Init()
	requireLogged(t, logs, LobbyGroup, "lobby create failed")
}

func TestOnCloseLogsUnexpectedGroupErrors(t *testing.T) {
	cases := map[string]func(t *testing.T, r *Room, ctx context.Context) string{
		"join": func(t *testing.T, r *Room, ctx context.Context) string {
			if res, err := r.Join(ctx); err != nil || res.Code != 200 {
				t.Fatalf("join: %+v err=%v", res, err)
			}
			return LobbyGroup
		},
		"create": func(t *testing.T, r *Room, ctx context.Context) string {
			return InstanceGroup(mustCreateRoom(t, r, ctx))
		},
		"enter": func(t *testing.T, r *Room, ctx context.Context) string {
			ownerCtx, _ := boundStub(t, carolID)
			id := mustCreateRoom(t, r, ownerCtx)
			mustEnterRoom(t, r, ctx, id)
			return InstanceGroup(id)
		},
	}
	for name, bind := range cases {
		t.Run(name, func(t *testing.T) {
			app := newFakeApp("room-10")
			r := New(app, "connector", nil)
			r.Init()
			_, s := boundStub(t, aliceID)
			ctx, captured := captureOnClose(s)
			group := bind(t, r, ctx)
			if len(captured.callbacks) != 1 {
				t.Fatalf("OnClose callbacks=%d want 1", len(captured.callbacks))
			}
			logs := captureRoomLogs(t)

			for _, expected := range []error{constants.ErrMemberNotFound, constants.ErrGroupNotFound} {
				app.removeMemberErr = expected
				captured.disconnect()
				requireNoLogs(t, logs)
			}
			app.removeMemberErr = errString("remove member failed")
			captured.disconnect()
			requireLogged(t, logs, aliceID, group, "remove member failed")
		})
	}
}
