package room

import (
	"context"
	"sync"
	"testing"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// stubLocatorKV 模拟 etcd KV，供 EtcdLocator 单测注入 Delete 失败。
type stubLocatorKV struct {
	mu        sync.Mutex
	data      map[string]string
	deleteErr error
}

func newStubLocatorKV() *stubLocatorKV {
	return &stubLocatorKV{data: make(map[string]string)}
}

func (s *stubLocatorKV) Put(ctx context.Context, key, val string, _ ...clientv3.OpOption) (*clientv3.PutResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = val
	return &clientv3.PutResponse{}, nil
}

func (s *stubLocatorKV) Get(ctx context.Context, key string, _ ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	val, ok := s.data[key]
	if !ok {
		return &clientv3.GetResponse{}, nil
	}
	return &clientv3.GetResponse{Kvs: []*mvccpb.KeyValue{{Key: []byte(key), Value: []byte(val)}}}, nil
}

func (s *stubLocatorKV) Delete(ctx context.Context, key string, _ ...clientv3.OpOption) (*clientv3.DeleteResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return nil, s.deleteErr
	}
	delete(s.data, key)
	return &clientv3.DeleteResponse{}, nil
}

func (s *stubLocatorKV) Compact(context.Context, int64, ...clientv3.CompactOption) (*clientv3.CompactResponse, error) {
	return nil, errString("compact unused")
}

func (s *stubLocatorKV) Do(context.Context, clientv3.Op) (clientv3.OpResponse, error) {
	return clientv3.OpResponse{}, errString("do unused")
}

func (s *stubLocatorKV) Txn(context.Context) clientv3.Txn {
	return nil
}

func (s *stubLocatorKV) drop(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
}

func (s *stubLocatorKV) has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data[key]
	return ok
}

func (s *stubLocatorKV) setDeleteErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteErr = err
}

func newStubEtcdLocator(t *testing.T, kv clientv3.KV) *EtcdLocator {
	t.Helper()
	cli := clientv3.NewCtxClient(context.Background())
	cli.KV = kv
	loc := &EtcdLocator{
		cli:          cli,
		owned:        make(map[string]string),
		ownerStarted: true,
		leaseID:      1,
	}
	t.Cleanup(func() { _ = loc.Close() })
	return loc
}

func locatorOwnedHas(loc *EtcdLocator, roomID string) bool {
	loc.mu.Lock()
	defer loc.mu.Unlock()
	_, ok := loc.owned[roomID]
	return ok
}

// TestEtcdLocatorFailedDeleteKeepsOwnedForReattach：etcd Delete 失败时
// owned 图必须仍保留 roomId，后续 reattach 仍能重挂该键；成功 Delete 才丢掉 owned 与目录键。
func TestEtcdLocatorFailedDeleteKeepsOwnedForReattach(t *testing.T) {
	kv := newStubLocatorKV()
	loc := newStubEtcdLocator(t, kv)
	ctx := context.Background()
	const roomID = "rid-owned-delete"

	if err := loc.PutOwned(ctx, roomID, "room-10", "alice"); err != nil {
		t.Fatal(err)
	}
	if !locatorOwnedHas(loc, roomID) {
		t.Fatal("PutOwned must record roomId in owned map")
	}
	if !kv.has(locatorKey(roomID)) {
		t.Fatal("PutOwned must write directory key")
	}

	kv.setDeleteErr(errString("etcd delete failed"))
	if err := loc.Delete(ctx, roomID); err == nil {
		t.Fatal("failed etcd delete must return error")
	}
	if !locatorOwnedHas(loc, roomID) {
		t.Fatal("failed etcd delete must keep roomId in owned map")
	}
	if !kv.has(locatorKey(roomID)) {
		t.Fatal("failed etcd delete must leave directory key")
	}

	// 模拟租约键丢失：reattach 只重挂 owned 图中的 roomId。
	kv.drop(locatorKey(roomID))
	loc.mu.Lock()
	err := loc.reattachLocked(ctx)
	loc.mu.Unlock()
	if err != nil {
		t.Fatalf("reattach after failed delete: %v", err)
	}
	if !kv.has(locatorKey(roomID)) {
		t.Fatal("reattach must rewrite a roomId still in the owned map")
	}
	sid, found, lookupErr := loc.Lookup(ctx, roomID)
	if lookupErr != nil || !found || sid != "room-10" {
		t.Fatalf("lookup after reattach sid=%q found=%v err=%v", sid, found, lookupErr)
	}

	kv.setDeleteErr(nil)
	if err := loc.Delete(ctx, roomID); err != nil {
		t.Fatal(err)
	}
	if locatorOwnedHas(loc, roomID) {
		t.Fatal("successful etcd delete must remove roomId from owned map")
	}
	if kv.has(locatorKey(roomID)) {
		t.Fatal("successful etcd delete must remove directory key")
	}
	sid, found, lookupErr = loc.Lookup(ctx, roomID)
	if lookupErr != nil || found || sid != "" {
		t.Fatalf("lookup after successful delete sid=%q found=%v err=%v", sid, found, lookupErr)
	}

	// 成功删除后再 reattach 不得把已回收键写回。
	loc.mu.Lock()
	err = loc.reattachLocked(ctx)
	loc.mu.Unlock()
	if err != nil {
		t.Fatalf("reattach after successful delete: %v", err)
	}
	if kv.has(locatorKey(roomID)) {
		t.Fatal("reattach must not rewrite a successfully deleted roomId")
	}
}

func TestEtcdLocatorKeepsRevokedBinds(t *testing.T) {
	kv := newStubLocatorKV()
	loc := newStubEtcdLocator(t, kv)
	ctx := context.Background()
	const roomID = "rid-revoked"
	if err := loc.PutOwned(ctx, roomID, "room-10", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := loc.putRevokedBinds(ctx, roomID, "room-10", "alice", bindRevocations{revoked: []string{"bob", "carol"}, pendingExit: []string{"carol"}}); err != nil {
		t.Fatal(err)
	}
	if err := loc.PutOwned(ctx, roomID, "room-10", "alice"); err != nil {
		t.Fatal(err)
	}
	kv.drop(locatorKey(roomID))
	loc.mu.Lock()
	err := loc.reattachLocked(ctx)
	loc.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	restarted := newStubEtcdLocator(t, kv)
	if revoked, err := LocatorBindRevoked(ctx, restarted, roomID, "bob"); err != nil || !revoked {
		t.Fatalf("revoked bind should persist: revoked=%v err=%v", revoked, err)
	}
	r := New(newFakeApp("room-10"), "connector", nil)
	r.SetLocator(restarted)
	if err := r.rebindOwned(ctx, roomID, "alice"); err != nil {
		t.Fatal(err)
	}
	if !r.owned.isRevoked(roomID, "bob") || r.owned.isPendingExit(roomID, "bob") {
		t.Fatal("rebind should restore revoked bind")
	}
	if !r.owned.isPendingExit(roomID, "carol") {
		t.Fatal("rebind should restore pending exit")
	}
	if revoked, err := LocatorBindRevoked(ctx, restarted, roomID, "bob"); err != nil || !revoked {
		t.Fatalf("rebind should keep revoked bind in directory: revoked=%v err=%v", revoked, err)
	}
	sid, owner, found, err := restarted.GetOwned(ctx, roomID)
	if err != nil || !found || sid != "room-10" || owner != "alice" {
		t.Fatalf("directory owner changed: %q %q %v %v", sid, owner, found, err)
	}
}
