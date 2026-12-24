package room

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// LocatorPrefix 集群实例房 roomId → serverId 目录前缀（etcd）。
const LocatorPrefix = "pitaya/room/loc/"

const locatorTimeout = 5 * time.Second

// Binding 目录中的一条实例房记录。Owner 供进程重启后恢复踢人鉴权。
type Binding struct {
	RoomID   string
	ServerID string
	Owner    string
}

type locatorRecord struct {
	ServerID string `json:"serverId"`
	Owner    string `json:"owner,omitempty"`
}

// Locator 跨进程查找实例房 owner。单体用内存；集群用 etcd，供 connector 在客户端只带 roomId 时粘性路由。
type Locator interface {
	Put(ctx context.Context, roomID, serverID string) error
	PutOwned(ctx context.Context, roomID, serverID, owner string) error
	Lookup(ctx context.Context, roomID string) (serverID string, found bool, err error)
	GetOwned(ctx context.Context, roomID string) (serverID, owner string, found bool, err error)
	List(ctx context.Context) ([]Binding, error)
	Delete(ctx context.Context, roomID string) error
}

func encodeLocatorValue(serverID, owner string) (string, error) {
	raw, err := json.Marshal(locatorRecord{ServerID: serverID, Owner: owner})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// parseLocatorValue 兼容旧值（纯 serverId）与新 JSON `{serverId,owner}`。
func parseLocatorValue(raw string) (serverID, owner string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if strings.HasPrefix(raw, "{") {
		var rec locatorRecord
		if err := json.Unmarshal([]byte(raw), &rec); err == nil {
			return strings.TrimSpace(rec.ServerID), strings.TrimSpace(rec.Owner)
		}
	}
	return raw, ""
}

func roomIDFromLocatorKey(key string) string {
	if !strings.HasPrefix(key, LocatorPrefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(key, LocatorPrefix))
}

// MemoryLocator 进程内目录，供单体与单测。
type MemoryLocator struct {
	mu    sync.Mutex
	rooms map[string]Binding
}

// NewMemoryLocator 创建空的内存目录。
func NewMemoryLocator() *MemoryLocator {
	return &MemoryLocator{rooms: make(map[string]Binding)}
}

// Put 登记 roomId 的 owner serverId（不改已有房主 uid）。
func (m *MemoryLocator) Put(ctx context.Context, roomID, serverID string) error {
	_, owner, found, err := m.GetOwned(ctx, roomID)
	if err != nil {
		return err
	}
	if !found {
		owner = ""
	}
	return m.PutOwned(ctx, roomID, serverID, owner)
}

// PutOwned 登记 roomId → serverId 与房主 uid。
func (m *MemoryLocator) PutOwned(_ context.Context, roomID, serverID, owner string) error {
	roomID = strings.TrimSpace(roomID)
	serverID = strings.TrimSpace(serverID)
	owner = strings.TrimSpace(owner)
	if roomID == "" || serverID == "" {
		return fmt.Errorf("room locator: roomId and serverId required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rooms[roomID] = Binding{RoomID: roomID, ServerID: serverID, Owner: owner}
	return nil
}

// Lookup 按 roomId 查 owner；未登记 found=false。
func (m *MemoryLocator) Lookup(ctx context.Context, roomID string) (string, bool, error) {
	sid, _, found, err := m.GetOwned(ctx, roomID)
	return sid, found, err
}

// GetOwned 按 roomId 查 serverId 与房主。
func (m *MemoryLocator) GetOwned(_ context.Context, roomID string) (string, string, bool, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return "", "", false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.rooms[roomID]
	if !ok || strings.TrimSpace(b.ServerID) == "" {
		return "", "", false, nil
	}
	return b.ServerID, b.Owner, true, nil
}

// PutBinding 写入一条目录记录，允许空 serverId，供单测注入坏键。
func (m *MemoryLocator) PutBinding(b Binding) {
	b.RoomID = strings.TrimSpace(b.RoomID)
	if b.RoomID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rooms[b.RoomID] = b
}

// List 返回当前全部目录项。
func (m *MemoryLocator) List(_ context.Context) ([]Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Binding, 0, len(m.rooms))
	for _, b := range m.rooms {
		out = append(out, b)
	}
	return out, nil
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

// Put 写入 roomId → serverId，保留已有房主 uid。
func (e *EtcdLocator) Put(ctx context.Context, roomID, serverID string) error {
	_, owner, found, err := e.GetOwned(ctx, roomID)
	if err != nil {
		return err
	}
	if !found {
		owner = ""
	}
	return e.PutOwned(ctx, roomID, serverID, owner)
}

// PutOwned 写入 roomId 的 serverId 与房主 uid。
func (e *EtcdLocator) PutOwned(ctx context.Context, roomID, serverID, owner string) error {
	if e == nil || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	serverID = strings.TrimSpace(serverID)
	owner = strings.TrimSpace(owner)
	if roomID == "" || serverID == "" {
		return fmt.Errorf("room locator: roomId and serverId required")
	}
	val, err := encodeLocatorValue(serverID, owner)
	if err != nil {
		return fmt.Errorf("room locator encode: %w", err)
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	if _, err := e.cli.Put(ctx, locatorKey(roomID), val); err != nil {
		return fmt.Errorf("room locator put: %w", err)
	}
	return nil
}

// Lookup 读取 roomId 的 owner serverId。
func (e *EtcdLocator) Lookup(ctx context.Context, roomID string) (string, bool, error) {
	sid, _, found, err := e.GetOwned(ctx, roomID)
	return sid, found, err
}

// GetOwned 读取 roomId 的 serverId 与房主。
func (e *EtcdLocator) GetOwned(ctx context.Context, roomID string) (string, string, bool, error) {
	if e == nil || e.cli == nil {
		return "", "", false, fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return "", "", false, nil
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := e.cli.Get(ctx, locatorKey(roomID))
	if err != nil {
		return "", "", false, fmt.Errorf("room locator get: %w", err)
	}
	if len(resp.Kvs) == 0 {
		return "", "", false, nil
	}
	sid, owner := parseLocatorValue(string(resp.Kvs[0].Value))
	if sid == "" {
		return "", "", false, nil
	}
	return sid, owner, true, nil
}

// List 列出 pitaya/room/loc/ 下全部目录项。无法解析 serverId 的键仍返回，供启动时清理。
func (e *EtcdLocator) List(ctx context.Context) ([]Binding, error) {
	if e == nil || e.cli == nil {
		return nil, fmt.Errorf("room locator closed")
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := e.cli.Get(ctx, LocatorPrefix, clientv3.WithPrefix())
	if err != nil {
		return nil, fmt.Errorf("room locator list: %w", err)
	}
	out := make([]Binding, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		roomID := roomIDFromLocatorKey(string(kv.Key))
		sid, owner := parseLocatorValue(string(kv.Value))
		out = append(out, Binding{RoomID: roomID, ServerID: sid, Owner: owner})
	}
	return out, nil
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
