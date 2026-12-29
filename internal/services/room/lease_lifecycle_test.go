package room

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// switchLease 让所有续租流保持存活，但 KeepAliveOnce 对指定租约失败。
type switchLease struct {
	clientv3.Lease
	mu      sync.Mutex
	next    clientv3.LeaseID
	failing clientv3.LeaseID
	streams map[clientv3.LeaseID]context.Context
	chans   map[clientv3.LeaseID]chan *clientv3.LeaseKeepAliveResponse
}

func newSwitchLease(failing clientv3.LeaseID) *switchLease {
	return &switchLease{
		next:    1,
		failing: failing,
		streams: make(map[clientv3.LeaseID]context.Context),
		chans:   make(map[clientv3.LeaseID]chan *clientv3.LeaseKeepAliveResponse),
	}
}

func (l *switchLease) Grant(context.Context, int64) (*clientv3.LeaseGrantResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.next++
	return &clientv3.LeaseGrantResponse{ID: l.next}, nil
}

func (l *switchLease) KeepAlive(ctx context.Context, id clientv3.LeaseID) (<-chan *clientv3.LeaseKeepAliveResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := make(chan *clientv3.LeaseKeepAliveResponse)
	l.streams[id], l.chans[id] = ctx, ch
	return ch, nil
}

func (l *switchLease) KeepAliveOnce(_ context.Context, id clientv3.LeaseID) (*clientv3.LeaseKeepAliveResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id == l.failing {
		return nil, errString("keepalive once failed")
	}
	return &clientv3.LeaseKeepAliveResponse{ID: id}, nil
}

func (l *switchLease) Close() error { return nil }

func (l *switchLease) stream(id clientv3.LeaseID) context.Context {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.streams[id]
}

func (l *switchLease) latest() clientv3.LeaseID {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.next
}

func runSwitchLoop(t *testing.T, kv clientv3.KV, lease *switchLease, rooms ...string) *EtcdLocator {
	t.Helper()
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
		<-done
	})
	synctest.Wait()
	if lease.stream(1) == nil {
		t.Fatal("keepaliveLoop did not start")
	}
	return loc
}

func TestKeepaliveLoopFollowsRefreshOwnerRegrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lease := newSwitchLease(1)
		loc := runSwitchLoop(t, newStubLocatorKV(), lease, "a")
		if err := loc.RefreshOwner(context.Background(), "room-10"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := lease.stream(2); s == nil || s.Err() != nil {
			t.Fatal("keepaliveLoop should renew the lease granted by RefreshOwner")
		}
		if lease.stream(1).Err() == nil {
			t.Fatal("keepaliveLoop should stop renewing the previous lease")
		}
		if got := lease.latest(); got != 2 {
			t.Fatalf("switching streams should reuse the new lease, latest=%d", got)
		}
	})
}

func TestKeepaliveLoopRetriesRefreshOwnerPartialReattach(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		captureRoomLogs(t)
		kv := &leaseStubKV{stubLocatorKV: newStubLocatorKV(), writes: make(map[string]int), failAt: func(n int) bool { return n == 2 }}
		lease := newSwitchLease(1)
		loc := runSwitchLoop(t, kv, lease, "a", "b")
		if err := loc.RefreshOwner(context.Background(), "room-10"); err == nil {
			t.Fatal("partial reattach should fail RefreshOwner")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if kv.written("a") != 1 || kv.written("b") != 1 {
			t.Fatalf("pending key should be retried promptly: a=%d b=%d", kv.written("a"), kv.written("b"))
		}
		if got := lease.latest(); got != 2 {
			t.Fatalf("retry should reuse the new lease, latest=%d", got)
		}
	})
}

// appliedThenFailKV 写入成功后向调用方返回错误。
type appliedThenFailKV struct {
	*stubLocatorKV
	failNext bool
}

func (k *appliedThenFailKV) Put(ctx context.Context, key, val string, opts ...clientv3.OpOption) (*clientv3.PutResponse, error) {
	resp, err := k.stubLocatorKV.Put(ctx, key, val, opts...)
	if err == nil && k.failNext {
		k.failNext = false
		return nil, errString("put timed out")
	}
	return resp, err
}

func TestKeepLocatorAliveRetriesAppliedLazyRebind(t *testing.T) {
	for _, regrant := range []bool{false, true} {
		t.Run(fmt.Sprintf("regrant=%v", regrant), func(t *testing.T) {
			captureRoomLogs(t)
			ctx := context.Background()
			kv := &appliedThenFailKV{stubLocatorKV: newStubLocatorKV()}
			old := newStubEtcdLocator(t, kv)
			if err := old.putRevokedBinds(ctx, "rid-1", "room-10", aliceID, bindRevocations{revoked: []string{bobID}}); err != nil {
				t.Fatal(err)
			}
			loc := newStubEtcdLocator(t, kv)
			lease := newSwitchLease(0)
			if regrant {
				lease.failing = 1
			}
			loc.cli.Lease = lease
			r := New(newFakeApp("room-10"), "connector", nil)
			r.SetLocator(loc)

			kv.failNext = true
			lazyRecover(r, "rid-1")
			if r.owned.has("rid-1") {
				t.Fatal("failed rebind must not own the room")
			}
			if err := r.KeepLocatorAlive(ctx); err != nil {
				t.Fatal(err)
			}
			if !r.owned.has("rid-1") || r.owned.owner("rid-1") != aliceID || !r.owned.isRevoked("rid-1", bobID) {
				t.Fatal("keepalive tick should finish the lazy rebind")
			}
			if !locatorOwnedHas(loc, "rid-1") {
				t.Fatal("locator should track the rebound key")
			}
		})
	}
}

func TestRegrantCarriesAppliedLazyRebind(t *testing.T) {
	captureRoomLogs(t)
	ctx := context.Background()
	kv := &appliedThenFailKV{stubLocatorKV: newStubLocatorKV()}
	if err := newStubEtcdLocator(t, kv).PutOwned(ctx, "rid-1", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	loc := newStubEtcdLocator(t, kv)
	loc.cli.Lease = newSwitchLease(1)
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(loc)
	kv.failNext = true
	lazyRecover(r, "rid-1")
	if err := loc.RefreshOwner(ctx, "room-10"); err != nil {
		t.Fatal(err)
	}
	if !locatorOwnedHas(loc, "rid-1") {
		t.Fatal("regrant should carry the applied rebind to the new lease")
	}
}

func TestKeepLocatorAliveDropsMissingRebindRetry(t *testing.T) {
	captureRoomLogs(t)
	ctx := context.Background()
	loc := &failingRevocationLocator{MemoryLocator: NewMemoryLocator()}
	if err := loc.PutOwned(ctx, "rid-1", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(loc)
	loc.fail = true
	lazyRecover(r, "rid-1")
	if err := r.KeepLocatorAlive(ctx); err == nil {
		t.Fatal("keepalive should report a failed rebind retry")
	}
	if err := loc.Delete(ctx, "rid-1"); err != nil {
		t.Fatal(err)
	}
	loc.fail = false
	if err := r.KeepLocatorAlive(ctx); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := loc.Lookup(ctx, "rid-1"); found || r.owned.has("rid-1") {
		t.Fatal("a removed directory key must not be restored")
	}
}

// fakeEtcd 支持范围读取、租约标记与事务，供清理测试使用。
type fakeEtcd struct {
	clientv3.KV
	mu        sync.Mutex
	rev       int64
	data      map[string]*mvccpb.KeyValue
	getErr    error
	putErr    error
	failPut   string
	txns      int
	beforeTxn func()
}

func newFakeEtcd() *fakeEtcd {
	return &fakeEtcd{data: make(map[string]*mvccpb.KeyValue)}
}

func opInt(op clientv3.Op, field string) int64 {
	return reflect.ValueOf(op).FieldByName(field).Int()
}

func (f *fakeEtcd) putLocked(key, val string, lease int64) {
	f.rev++
	create := f.rev
	if cur, ok := f.data[key]; ok {
		create = cur.CreateRevision
	}
	f.data[key] = &mvccpb.KeyValue{Key: []byte(key), Value: []byte(val), CreateRevision: create, ModRevision: f.rev, Lease: lease}
}

func (f *fakeEtcd) set(key, val string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putLocked(key, val, 0)
}

func (f *fakeEtcd) drop(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.data, key)
}

func (f *fakeEtcd) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.data[key]
	return ok
}

func (f *fakeEtcd) lease(key string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kv, ok := f.data[key]; ok {
		return kv.Lease
	}
	return -1
}

func (f *fakeEtcd) keysLocked(op clientv3.Op) []string {
	start, end := string(op.KeyBytes()), string(op.RangeBytes())
	if end == "" {
		if _, ok := f.data[start]; ok {
			return []string{start}
		}
		return nil
	}
	var keys []string
	for k := range f.data {
		if k >= start && k < end {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

func (f *fakeEtcd) Put(_ context.Context, key, val string, opts ...clientv3.OpOption) (*clientv3.PutResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return nil, f.putErr
	}
	if key == f.failPut {
		return nil, errString("put failed")
	}
	f.putLocked(key, val, opInt(clientv3.OpPut(key, val, opts...), "leaseID"))
	return &clientv3.PutResponse{}, nil
}

func (f *fakeEtcd) Get(_ context.Context, key string, opts ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	op := clientv3.OpGet(key, opts...)
	keys := f.keysLocked(op)
	resp := &clientv3.GetResponse{Count: int64(len(keys))}
	if op.IsCountOnly() {
		return resp, nil
	}
	if limit := int(opInt(op, "limit")); limit > 0 {
		if len(keys) > limit {
			keys, resp.More = keys[:limit], true
		}
	}
	for _, k := range keys {
		resp.Kvs = append(resp.Kvs, f.data[k])
	}
	return resp, nil
}

func (f *fakeEtcd) deleteLocked(op clientv3.Op) {
	for _, k := range f.keysLocked(op) {
		delete(f.data, k)
	}
}

func (f *fakeEtcd) Delete(_ context.Context, key string, opts ...clientv3.OpOption) (*clientv3.DeleteResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteLocked(clientv3.OpDelete(key, opts...))
	return &clientv3.DeleteResponse{}, nil
}

func (f *fakeEtcd) Txn(context.Context) clientv3.Txn { return &fakeTxn{f: f} }

type fakeTxn struct {
	f     *fakeEtcd
	conds []clientv3.Cmp
	ops   []clientv3.Op
}

func (t *fakeTxn) If(cs ...clientv3.Cmp) clientv3.Txn { t.conds = cs; return t }
func (t *fakeTxn) Then(ops ...clientv3.Op) clientv3.Txn {
	t.ops = ops
	return t
}
func (t *fakeTxn) Else(...clientv3.Op) clientv3.Txn { return t }

func (t *fakeTxn) Commit() (*clientv3.TxnResponse, error) {
	f := t.f
	f.txns++
	if hook := f.beforeTxn; hook != nil {
		f.beforeTxn = nil
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range t.conds {
		cmp := pb.Compare(c)
		kv := f.data[string(cmp.Key)]
		if kv == nil {
			kv = &mvccpb.KeyValue{}
		}
		var got, want int64
		switch cmp.Target {
		case pb.Compare_CREATE:
			got, want = kv.CreateRevision, cmp.GetCreateRevision()
		case pb.Compare_MOD:
			got, want = kv.ModRevision, cmp.GetModRevision()
		case pb.Compare_LEASE:
			got, want = kv.Lease, cmp.GetLease()
		default:
			return nil, errors.New("unsupported compare")
		}
		ok := (cmp.Result == pb.Compare_EQUAL && got == want) || (cmp.Result == pb.Compare_GREATER && got > want)
		if !ok {
			return &clientv3.TxnResponse{}, nil
		}
	}
	for _, op := range t.ops {
		switch {
		case op.IsDelete():
			f.deleteLocked(op)
		case op.IsPut():
			if f.putErr != nil {
				return nil, f.putErr
			}
			f.putLocked(string(op.KeyBytes()), string(op.ValueBytes()), opInt(op, "leaseID"))
		default:
			return nil, errors.New("unsupported txn op")
		}
	}
	return &clientv3.TxnResponse{Succeeded: true}, nil
}

type cleanupFixture struct {
	kv  *fakeEtcd
	loc *EtcdLocator
	r   *Room
	now time.Time
}

func newCleanupFixture(t *testing.T) *cleanupFixture {
	t.Helper()
	captureRoomLogs(t)
	kv := newFakeEtcd()
	loc := newStubEtcdLocator(t, kv)
	loc.EnableCleanup("pitaya/", "pitaya/", "room")
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(loc)
	f := &cleanupFixture{kv: kv, loc: loc, r: r, now: time.Now()}
	f.online("room-10")
	return f
}

func (f *cleanupFixture) online(id string)  { f.kv.set("pitaya/servers/room/"+id, "{}") }
func (f *cleanupFixture) offline(id string) { f.kv.drop("pitaya/servers/room/" + id) }

func (f *cleanupFixture) group(roomID string) {
	f.kv.set("pitaya/groups/inst:"+roomID, "")
	f.kv.set("pitaya/groups/inst:"+roomID+"/uids/alice", "")
}

func (f *cleanupFixture) hasGroup(roomID string) bool {
	return f.kv.has("pitaya/groups/inst:"+roomID) || f.kv.has("pitaya/groups/inst:"+roomID+"/uids/alice")
}

func (f *cleanupFixture) orphan(roomID, owner string) {
	f.kv.set(groupIndexKey(roomID), owner)
	f.group(roomID)
}

func (f *cleanupFixture) sweepFor(d time.Duration) {
	for end := f.now.Add(d); !f.now.After(end); f.now = f.now.Add(leaseCleanupInterval) {
		f.r.sweepLeaseLeftovers(context.Background(), f.loc, f.now)
	}
}

func TestCleanupDeletesGroupOfGoneOwner(t *testing.T) {
	f := newCleanupFixture(t)
	f.orphan("rid-1", "room-11")
	f.sweepFor(ownerGoneGrace - leaseCleanupInterval)
	if !f.hasGroup("rid-1") {
		t.Fatal("group must stay during the grace period")
	}
	f.sweepFor(leaseCleanupInterval)
	if f.hasGroup("rid-1") || f.kv.has(groupIndexKey("rid-1")) {
		t.Fatal("group of a gone owner should be deleted")
	}
}

func TestCleanupKeepsGroupOfLiveOwner(t *testing.T) {
	f := newCleanupFixture(t)
	f.online("room-11")
	f.orphan("rid-1", "room-11")
	f.sweepFor(3 * ownerGoneGrace)
	if !f.hasGroup("rid-1") {
		t.Fatal("group of a live owner recovering from a lease lapse must stay")
	}

	// owner 短暂离线后回来，离线时长重新计算。
	f.offline("room-11")
	f.sweepFor(ownerGoneGrace - leaseCleanupInterval)
	f.online("room-11")
	f.sweepFor(0)
	f.offline("room-11")
	f.sweepFor(ownerGoneGrace - leaseCleanupInterval)
	if !f.hasGroup("rid-1") {
		t.Fatal("a returning owner should reset the grace period")
	}
}

func TestCleanupKeepsGroupWithDirectoryKey(t *testing.T) {
	f := newCleanupFixture(t)
	f.orphan("rid-1", "room-11")
	if _, err := f.kv.Put(context.Background(), locatorKey("rid-1"), `{"serverId":"room-11"}`, clientv3.WithLease(9)); err != nil {
		t.Fatal(err)
	}
	f.sweepFor(2 * ownerGoneGrace)
	if !f.hasGroup("rid-1") {
		t.Fatal("group with a live directory key must stay")
	}
}

func TestCleanupLosesRaceToReturningOwner(t *testing.T) {
	f := newCleanupFixture(t)
	f.orphan("rid-1", "room-11")
	f.kv.beforeTxn = func() { f.online("room-11") }
	f.sweepFor(ownerGoneGrace)
	if !f.hasGroup("rid-1") {
		t.Fatal("cleanup must not delete after the owner came back")
	}
}

func TestCleanupSkipsWhenDiscoveryIsUnreliable(t *testing.T) {
	f := newCleanupFixture(t)
	f.orphan("rid-1", "room-11")
	f.offline("room-10")
	f.sweepFor(2 * ownerGoneGrace)
	if !f.hasGroup("rid-1") {
		t.Fatal("cleanup must not run while this server is missing from discovery")
	}

	f.online("room-10")
	f.sweepFor(ownerGoneGrace - leaseCleanupInterval)
	f.kv.getErr = errString("etcd down")
	f.sweepFor(0)
	f.kv.getErr = nil
	f.sweepFor(ownerGoneGrace - leaseCleanupInterval)
	if !f.hasGroup("rid-1") {
		t.Fatal("an etcd error should reset the grace period")
	}
}

func TestCleanupIgnoresUnindexedGroups(t *testing.T) {
	f := newCleanupFixture(t)
	f.group("rid-old")
	f.sweepFor(2 * ownerGoneGrace)
	if !f.hasGroup("rid-old") {
		t.Fatal("groups with an unknown owner must stay")
	}
}

func TestCleanupOwnGroups(t *testing.T) {
	f := newCleanupFixture(t)
	ctx := context.Background()
	ownerCtx, _ := boundStub(t, aliceID)
	live := mustCreateRoom(t, f.r, ownerCtx)
	if !f.kv.has(groupIndexKey(live)) {
		t.Fatal("Create should index the group")
	}
	f.group(live)
	f.kv.drop(locatorKey(live))
	f.orphan("rid-stale", "room-10")

	f.sweepFor(0)
	if !f.hasGroup(live) {
		t.Fatal("an owned room must keep its group during a lease lapse")
	}
	if f.hasGroup("rid-stale") || f.kv.has(groupIndexKey("rid-stale")) {
		t.Fatal("a stale group of this serverId should be deleted")
	}

	mustExitRoom(t, f.r, ownerCtx, live)
	if f.kv.has(groupIndexKey(live)) {
		t.Fatal("reclaim should remove the group index")
	}

	f.kv.set(locatorKey("rid-2"), "room-10")
	if err := f.r.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.kv.has(groupIndexKey("rid-2")) || f.kv.lease(locatorKey("rid-2")) != 1 {
		t.Fatal("Recover should index and lease this server's legacy key")
	}
}

func TestCleanupLegacyLocatorKeys(t *testing.T) {
	for name, value := range map[string]string{
		"plain": "room-11",
		"json":  `{"serverId":"room-11","owner":"1"}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.online("room-11")
			f.kv.set(locatorKey("rid-1"), value)
			f.group("rid-1")

			f.sweepFor(2 * ownerGoneGrace)
			if sid, found, err := f.loc.Lookup(context.Background(), "rid-1"); err != nil || !found || sid != "room-11" {
				t.Fatalf("legacy key of a live owner must stay: %q %v %v", sid, found, err)
			}

			f.offline("room-11")
			f.sweepFor(ownerGoneGrace - leaseCleanupInterval)
			if !f.kv.has(locatorKey("rid-1")) {
				t.Fatal("legacy key must stay during the grace period")
			}
			f.sweepFor(leaseCleanupInterval)
			if f.kv.has(locatorKey("rid-1")) || f.hasGroup("rid-1") {
				t.Fatal("legacy key and group of a gone owner should be deleted")
			}
		})
	}
}

func TestCleanupKeepsRewrittenLegacyKey(t *testing.T) {
	f := newCleanupFixture(t)
	f.kv.set(locatorKey("rid-1"), "room-11")
	f.kv.beforeTxn = func() {
		_, _ = f.kv.Put(context.Background(), locatorKey("rid-1"), `{"serverId":"room-11"}`, clientv3.WithLease(7))
	}
	f.sweepFor(ownerGoneGrace)
	if f.kv.lease(locatorKey("rid-1")) != 7 {
		t.Fatal("a key rebound by its owner must stay")
	}
}

func TestCleanupIsBounded(t *testing.T) {
	f := newCleanupFixture(t)
	total := leaseCleanupBatch*2 + 1
	for i := range total {
		f.orphan(fmt.Sprintf("rid-%03d", i), "room-10")
	}
	f.sweepFor(0)
	left := 0
	for i := range total {
		if f.hasGroup(fmt.Sprintf("rid-%03d", i)) {
			left++
		}
	}
	if left != total-leaseCleanupBatch {
		t.Fatalf("one sweep should clean %d groups, left=%d", leaseCleanupBatch, left)
	}
	f.sweepFor(leaseCleanupInterval)
	for i := range total {
		if f.hasGroup(fmt.Sprintf("rid-%03d", i)) {
			t.Fatal("later sweeps should continue from the cursor")
		}
	}
}

func TestCleanupLoopStopsOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newCleanupFixture(t)
		f.orphan("rid-1", "room-10")
		f.r.AfterInit()
		time.Sleep(leaseCleanupInterval + time.Second)
		synctest.Wait()
		if f.hasGroup("rid-1") {
			t.Fatal("background cleanup should run")
		}
		f.r.BeforeShutdown()
		f.orphan("rid-2", "room-10")
		time.Sleep(2 * leaseCleanupInterval)
		synctest.Wait()
		if !f.hasGroup("rid-2") {
			t.Fatal("cleanup should stop on shutdown")
		}
	})
}

func TestDroppedRebindRetryForgetsAdoptedKey(t *testing.T) {
	captureRoomLogs(t)
	ctx := context.Background()
	kv := &appliedThenFailKV{stubLocatorKV: newStubLocatorKV()}
	if err := newStubEtcdLocator(t, kv).PutOwned(ctx, "rid-1", "room-10", aliceID); err != nil {
		t.Fatal(err)
	}
	loc := newStubEtcdLocator(t, kv)
	loc.cli.Lease = newSwitchLease(1)
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(loc)
	kv.failNext = true
	lazyRecover(r, "rid-1")
	if err := loc.RefreshOwner(ctx, "room-10"); err != nil {
		t.Fatal(err)
	}
	if !locatorOwnedHas(loc, "rid-1") {
		t.Fatal("regrant should adopt the key")
	}
	kv.drop(locatorKey("rid-1"))
	if err := r.KeepLocatorAlive(ctx); err != nil {
		t.Fatal(err)
	}
	if locatorOwnedHas(loc, "rid-1") {
		t.Fatal("dropped rebind retry should forget the adopted key")
	}
	loc.mu.Lock()
	err := loc.reattachLocked(ctx)
	loc.mu.Unlock()
	if err != nil || kv.has(locatorKey("rid-1")) {
		t.Fatalf("a later reattach must not restore the dropped key: err=%v", err)
	}
}

type revokedErrLocator struct {
	*MemoryLocator
	err error
}

func (l *revokedErrLocator) revokedBinds(ctx context.Context, roomID string) (bindRevocations, error) {
	if l.err != nil {
		return bindRevocations{}, l.err
	}
	return l.MemoryLocator.revokedBinds(ctx, roomID)
}

func TestKeepLocatorAliveRetriesEarlyRebindFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("group create", func(t *testing.T) {
		captureRoomLogs(t)
		app := &groupErrApp{fakeApp: newFakeApp("room-10"), createErr: errString("group create failed")}
		loc := NewMemoryLocator()
		_ = loc.PutOwned(ctx, "rid-1", "room-10", aliceID)
		r := New(app, "connector", nil)
		r.SetLocator(loc)
		lazyRecover(r, "rid-1")
		app.createErr = nil
		if err := r.KeepLocatorAlive(ctx); err != nil || !r.owned.has("rid-1") {
			t.Fatalf("keepalive should retry after GroupCreate failure: err=%v", err)
		}
	})
	t.Run("revocations", func(t *testing.T) {
		captureRoomLogs(t)
		loc := &revokedErrLocator{MemoryLocator: NewMemoryLocator(), err: errString("revocation read failed")}
		_ = loc.PutOwned(ctx, "rid-1", "room-10", aliceID)
		r := New(newFakeApp("room-10"), "connector", nil)
		r.SetLocator(loc)
		lazyRecover(r, "rid-1")
		loc.err = nil
		if err := r.KeepLocatorAlive(ctx); err != nil || !r.owned.has("rid-1") {
			t.Fatalf("keepalive should retry after revocation read failure: err=%v", err)
		}
	})
	t.Run("group index", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.loc.cli.Lease = newSwitchLease(0)
		f.kv.set(locatorKey("rid-1"), `{"serverId":"room-10","owner":"1"}`)
		f.kv.failPut = groupIndexKey("rid-1")
		lazyRecover(f.r, "rid-1")
		f.kv.failPut = ""
		if err := f.r.KeepLocatorAlive(ctx); err != nil || !f.r.owned.has("rid-1") {
			t.Fatalf("keepalive should retry after index failure: err=%v", err)
		}
	})
}

func TestRebindRetrySetIsBounded(t *testing.T) {
	captureRoomLogs(t)
	ctx := context.Background()
	app := &groupErrApp{fakeApp: newFakeApp("room-10"), createErr: errString("group create failed")}
	loc := NewMemoryLocator()
	r := New(app, "connector", nil)
	r.SetLocator(loc)
	for i := range defaultMaxRoomsPerProcess + 5 {
		id := fmt.Sprintf("rid-%d", i)
		_ = loc.PutOwned(ctx, id, "room-10", aliceID)
		lazyRecover(r, id)
	}
	if n := len(r.rebindRetry); n != defaultMaxRoomsPerProcess {
		t.Fatalf("rebind retries=%d want %d", n, defaultMaxRoomsPerProcess)
	}
}

func TestReturningOwnerDropsCleanedRoom(t *testing.T) {
	for _, mode := range []string{"reattach", "pending", "request"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			f := newCleanupFixture(t)
			lease := newSwitchLease(0)
			f.loc.cli.Lease = lease
			ownerCtx, _ := boundStub(t, aliceID)
			gone := mustCreateRoom(t, f.r, ownerCtx)
			otherCtx, _ := boundStub(t, bobID)
			kept := mustCreateRoom(t, f.r, otherCtx)

			if err := f.r.KeepLocatorAlive(ctx); err != nil {
				t.Fatal(err)
			}
			if f.kv.txns != 0 {
				t.Fatalf("normal keepalive should not use transactions, got %d", f.kv.txns)
			}

			// 分区期间目录键过期，其它副本清理了 gone 的 Group 与索引。
			f.kv.drop(locatorKey(gone))
			f.kv.drop(locatorKey(kept))
			f.kv.drop(groupIndexKey(gone))
			_ = f.r.app.GroupDelete(ctx, InstanceGroup(gone))

			switch mode {
			case "reattach", "request":
				if err := f.loc.regrantAndReattach(ctx, 1); err != nil {
					t.Fatal(err)
				}
			case "pending":
				f.kv.putErr = errString("etcd down")
				if err := f.loc.regrantAndReattach(ctx, 1); err == nil {
					t.Fatal("regrant should fail to reattach")
				}
				f.kv.putErr = nil
			}
			if mode == "request" {
				look, err := f.r.Lookup(ownerCtx, &LookupReq{RoomID: gone})
				if err != nil || look.Code != 404 {
					t.Fatalf("lookup of a cleaned room: %+v err=%v", look, err)
				}
			}
			if err := f.r.KeepLocatorAlive(ctx); err != nil {
				t.Fatal(err)
			}
			if f.kv.has(locatorKey(gone)) || f.r.owned.has(gone) || locatorOwnedHas(f.loc, gone) {
				t.Fatal("a cleaned room must be dropped and not republished")
			}
			if _, ok := f.r.uidRoom[aliceID]; ok {
				t.Fatal("dropped room should release its member mapping")
			}
			if f.kv.lease(locatorKey(kept)) != 2 || !f.r.owned.has(kept) {
				t.Fatal("a room whose group survived should be reattached")
			}
			mustCreateRoom(t, f.r, ownerCtx)
		})
	}
}

func TestEnsureOwnedDoesNotWaitForLocatorLock(t *testing.T) {
	f := newCleanupFixture(t)
	ownerCtx, _ := boundStub(t, aliceID)
	id := mustCreateRoom(t, f.r, ownerCtx)

	f.loc.mu.Lock()
	done := make(chan struct{})
	go func() {
		lazyRecover(f.r, id)
		close(done)
	}()
	select {
	case <-done:
		f.loc.mu.Unlock()
	case <-time.After(2 * time.Second):
		f.loc.mu.Unlock()
		<-done
		t.Fatal("ensureOwned waited for the locator lock")
	}

	f.loc.mu.Lock()
	f.loc.markGroupLostLocked(id)
	f.loc.mu.Unlock()
	f.kv.drop(locatorKey(id))
	lazyRecover(f.r, id)
	if f.r.owned.has(id) {
		t.Fatal("ensureOwned should drop a cleaned room")
	}
}
