package room

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// LocatorPrefix 集群实例房 roomId → serverId 目录前缀（etcd）。
const LocatorPrefix = "pitaya/room/loc/"

const locatorTimeout = 5 * time.Second

// Locator 跨进程查找实例房 owner。单体用内存；集群用 etcd，供 connector 在客户端只带 roomId 时粘性路由。
type Locator interface {
	Put(ctx context.Context, roomID, serverID string) error
	Lookup(ctx context.Context, roomID string) (serverID string, found bool, err error)
	Delete(ctx context.Context, roomID string) error
}

// MemoryLocator 进程内目录，供单体与单测。
type MemoryLocator struct {
	mu    sync.Mutex
	rooms map[string]string
}

// NewMemoryLocator 创建空的内存目录。
func NewMemoryLocator() *MemoryLocator {
	return &MemoryLocator{rooms: make(map[string]string)}
}

// Put 登记 roomId 的 owner serverId。
func (m *MemoryLocator) Put(_ context.Context, roomID, serverID string) error {
	roomID = strings.TrimSpace(roomID)
	serverID = strings.TrimSpace(serverID)
	if roomID == "" || serverID == "" {
		return fmt.Errorf("room locator: roomId and serverId required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rooms[roomID] = serverID
	return nil
}

// Lookup 按 roomId 查 owner；未登记 found=false。
func (m *MemoryLocator) Lookup(_ context.Context, roomID string) (string, bool, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return "", false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sid, ok := m.rooms[roomID]
	return sid, ok, nil
}

// Delete 去掉 roomId 目录项（回收空房时调用）。
func (m *MemoryLocator) Delete(_ context.Context, roomID string) error {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rooms, roomID)
	return nil
}

// EtcdLocator 把 roomId → serverId 写到 etcd，集群各 connector / room 共享。
type EtcdLocator struct {
	cli *clientv3.Client
}

// NewEtcdLocator 连接 etcd；endpoints 为空则失败。
func NewEtcdLocator(endpoints []string) (*EtcdLocator, error) {
	eps := make([]string, 0, len(endpoints))
	for _, e := range endpoints {
		e = strings.TrimSpace(e)
		if e != "" {
			eps = append(eps, e)
		}
	}
	if len(eps) == 0 {
		return nil, fmt.Errorf("room locator: empty etcd endpoints")
	}
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   eps,
		DialTimeout: locatorTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("room locator dial: %w", err)
	}
	return &EtcdLocator{cli: cli}, nil
}

// Close 关闭 etcd 客户端。
func (e *EtcdLocator) Close() error {
	if e == nil || e.cli == nil {
		return nil
	}
	err := e.cli.Close()
	e.cli = nil
	return err
}

func locatorKey(roomID string) string {
	return LocatorPrefix + roomID
}

func withLocatorTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, locatorTimeout)
}

// Put 写入 roomId → serverId。
func (e *EtcdLocator) Put(ctx context.Context, roomID, serverID string) error {
	if e == nil || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	serverID = strings.TrimSpace(serverID)
	if roomID == "" || serverID == "" {
		return fmt.Errorf("room locator: roomId and serverId required")
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	if _, err := e.cli.Put(ctx, locatorKey(roomID), serverID); err != nil {
		return fmt.Errorf("room locator put: %w", err)
	}
	return nil
}

// Lookup 读取 roomId 的 owner。
func (e *EtcdLocator) Lookup(ctx context.Context, roomID string) (string, bool, error) {
	if e == nil || e.cli == nil {
		return "", false, fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return "", false, nil
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := e.cli.Get(ctx, locatorKey(roomID))
	if err != nil {
		return "", false, fmt.Errorf("room locator get: %w", err)
	}
	if len(resp.Kvs) == 0 {
		return "", false, nil
	}
	sid := strings.TrimSpace(string(resp.Kvs[0].Value))
	if sid == "" {
		return "", false, nil
	}
	return sid, true, nil
}

// Delete 删除 roomId 目录项。
func (e *EtcdLocator) Delete(ctx context.Context, roomID string) error {
	if e == nil || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	if _, err := e.cli.Delete(ctx, locatorKey(roomID)); err != nil {
		return fmt.Errorf("room locator delete: %w", err)
	}
	return nil
}
