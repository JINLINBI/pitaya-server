package cfgmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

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

// MemoryStore 进程内快照存储，供单测模拟 etcd。
type MemoryStore struct {
	mu   sync.Mutex
	raw  []byte
	puts int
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
	defer s.mu.Unlock()
	s.raw = raw
	s.puts++
	return nil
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

func withStoreTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, storeTimeout)
}
