package cfgmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// EtcdSnapshotKey 集群当前已校验配置快照（后加入 / 重启节点拉取）。
const EtcdSnapshotKey = "pitaya/cfg/snapshot"

const storeTimeout = 5 * time.Second

// SnapshotStore 持久化当前集群快照；Get 未找到时 found=false。
type SnapshotStore interface {
	Put(ctx context.Context, snap Snapshot) error
	Get(ctx context.Context) (snap Snapshot, found bool, err error)
}

// ConditionalStore 仅在键尚不存在时写入，避免首启种子盖掉刚写入的更新快照。
type ConditionalStore interface {
	PutIfAbsent(ctx context.Context, snap Snapshot) (written bool, err error)
}

// SnapshotWatcher 在快照键变更时通知；运行中节点用来追上错过的 NATS 广播。
type SnapshotWatcher interface {
	Watch(ctx context.Context) (<-chan struct{}, error)
}

// MemoryStore 进程内快照存储，供单测模拟 etcd。
type MemoryStore struct {
	mu       sync.Mutex
	raw      []byte
	puts     int
	rev      int64
	watchers []chan struct{}
}

// Puts 返回成功写入次数。
func (s *MemoryStore) Puts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.puts
}

// Put 覆盖当前快照。
func (s *MemoryStore) Put(_ context.Context, snap Snapshot) error {
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.raw = raw
	s.puts++
	s.rev++
	watchers := append([]chan struct{}(nil), s.watchers...)
	s.mu.Unlock()
	for _, ch := range watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return nil
}

// PutIfAbsent 仅在当前无快照时写入。
func (s *MemoryStore) PutIfAbsent(_ context.Context, snap Snapshot) (bool, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	if len(s.raw) != 0 {
		s.mu.Unlock()
		return false, nil
	}
	s.raw = raw
	s.puts++
	s.rev++
	watchers := append([]chan struct{}(nil), s.watchers...)
	s.mu.Unlock()
	for _, ch := range watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return true, nil
}

// GetWithRevision 返回快照及其存储修订号（后写覆盖会增大）。
func (s *MemoryStore) GetWithRevision(_ context.Context) (Snapshot, bool, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.raw) == 0 {
		return Snapshot{}, false, s.rev, nil
	}
	var snap Snapshot
	if err := json.Unmarshal(s.raw, &snap); err != nil {
		return Snapshot{}, false, s.rev, err
	}
	return snap, true, s.rev, nil
}

// Watch 在 Put 后通知；ctx 取消时关闭通道。
func (s *MemoryStore) Watch(ctx context.Context) (<-chan struct{}, error) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.watchers = append(s.watchers, ch)
	s.mu.Unlock()
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		defer s.mu.Unlock()
		for i, w := range s.watchers {
			if w == ch {
				s.watchers = append(s.watchers[:i], s.watchers[i+1:]...)
				close(ch)
				return
			}
		}
	}()
	return ch, nil
}

// Get 返回已存快照。
func (s *MemoryStore) Get(_ context.Context) (Snapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.raw) == 0 {
		return Snapshot{}, false, nil
	}
	var snap Snapshot
	if err := json.Unmarshal(s.raw, &snap); err != nil {
		return Snapshot{}, false, err
	}
	return snap, true, nil
}

// EtcdStore 把快照放到 etcd，供后加入节点 CatchUp。
type EtcdStore struct {
	cli *clientv3.Client
	key string
}

// NewEtcdStore 连接 etcd；endpoints 为空则失败。
func NewEtcdStore(endpoints []string) (*EtcdStore, error) {
	eps := make([]string, 0, len(endpoints))
	for _, e := range endpoints {
		e = strings.TrimSpace(e)
		if e != "" {
			eps = append(eps, e)
		}
	}
	if len(eps) == 0 {
		return nil, fmt.Errorf("cfg etcd store: empty endpoints")
	}
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   eps,
		DialTimeout: storeTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("cfg etcd store dial: %w", err)
	}
	return &EtcdStore{cli: cli, key: EtcdSnapshotKey}, nil
}

// Close 关闭 etcd 客户端。
func (s *EtcdStore) Close() error {
	if s == nil || s.cli == nil {
		return nil
	}
	err := s.cli.Close()
	s.cli = nil
	return err
}

// Put 写入当前快照。
func (s *EtcdStore) Put(ctx context.Context, snap Snapshot) error {
	if s == nil || s.cli == nil {
		return fmt.Errorf("cfg etcd store closed")
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	ctx, cancel := withStoreTimeout(ctx)
	defer cancel()
	if _, err := s.cli.Put(ctx, s.key, string(raw)); err != nil {
		return fmt.Errorf("cfg etcd put: %w", err)
	}
	return nil
}

// PutIfAbsent 仅当 pitaya/cfg/snapshot 尚不存在时写入。
func (s *EtcdStore) PutIfAbsent(ctx context.Context, snap Snapshot) (bool, error) {
	if s == nil || s.cli == nil {
		return false, fmt.Errorf("cfg etcd store closed")
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return false, err
	}
	ctx, cancel := withStoreTimeout(ctx)
	defer cancel()
	txn, err := s.cli.Txn(ctx).
		If(clientv3.Compare(clientv3.CreateRevision(s.key), "=", 0)).
		Then(clientv3.OpPut(s.key, string(raw))).
		Commit()
	if err != nil {
		return false, fmt.Errorf("cfg etcd put-if-absent: %w", err)
	}
	return txn.Succeeded, nil
}

// Watch 订阅快照键；收到 PUT 时向通道投递（缓冲 1，慢消费者合并通知）。
func (s *EtcdStore) Watch(ctx context.Context) (<-chan struct{}, error) {
	if s == nil || s.cli == nil {
		return nil, fmt.Errorf("cfg etcd store closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out := make(chan struct{}, 1)
	wch := s.cli.Watch(ctx, s.key)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case resp, ok := <-wch:
				if !ok {
					return
				}
				if resp.Err() != nil {
					continue
				}
				changed := false
				for _, ev := range resp.Events {
					if ev.Type == mvccpb.PUT {
						changed = true
						break
					}
				}
				if !changed {
					continue
				}
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out, nil
}

// Get 读取当前快照；键不存在时 found=false。
func (s *EtcdStore) Get(ctx context.Context) (Snapshot, bool, error) {
	if s == nil || s.cli == nil {
		return Snapshot{}, false, fmt.Errorf("cfg etcd store closed")
	}
	ctx, cancel := withStoreTimeout(ctx)
	defer cancel()
	resp, err := s.cli.Get(ctx, s.key)
	if err != nil {
		return Snapshot{}, false, fmt.Errorf("cfg etcd get: %w", err)
	}
	if len(resp.Kvs) == 0 {
		return Snapshot{}, false, nil
	}
	var snap Snapshot
	if err := json.Unmarshal(resp.Kvs[0].Value, &snap); err != nil {
		return Snapshot{}, false, fmt.Errorf("cfg etcd snapshot decode: %w", err)
	}
	return snap, true, nil
}

// GetWithRevision 返回快照与 etcd ModRevision，供运行中只应用更新的修订。
func (s *EtcdStore) GetWithRevision(ctx context.Context) (Snapshot, bool, int64, error) {
	if s == nil || s.cli == nil {
		return Snapshot{}, false, 0, fmt.Errorf("cfg etcd store closed")
	}
	ctx, cancel := withStoreTimeout(ctx)
	defer cancel()
	resp, err := s.cli.Get(ctx, s.key)
	if err != nil {
		return Snapshot{}, false, 0, fmt.Errorf("cfg etcd get: %w", err)
	}
	if len(resp.Kvs) == 0 {
		rev := int64(0)
		if resp.Header != nil {
			rev = resp.Header.Revision
		}
		return Snapshot{}, false, rev, nil
	}
	var snap Snapshot
	if err := json.Unmarshal(resp.Kvs[0].Value, &snap); err != nil {
		return Snapshot{}, false, resp.Kvs[0].ModRevision, fmt.Errorf("cfg etcd snapshot decode: %w", err)
	}
	return snap, true, resp.Kvs[0].ModRevision, nil
}

func withStoreTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, storeTimeout)
}
