package room

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JINLINBI/pitaya-server/internal/obs"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// LocatorPrefix 集群实例房 roomId → serverId 目录前缀（etcd）。
const LocatorPrefix = "pitaya/room/loc/"

const locatorTimeout = 5 * time.Second

const (
	// leaseRetryDelay 是重新申请租约或重挂目录键失败后的重试间隔。
	leaseRetryDelay = time.Second
	// leaseLogInterval 限制租约恢复失败日志的频率。
	leaseLogInterval = time.Minute
)

// LocatorLeaseTTL 集群目录租约时长，也是同一 serverId 的重启窗口。
// 须长于常规排空 + 拉起（默认 DRAIN_TIMEOUT=15s），短于永久下线后目录可残留的时间。
// 存活 owner 按 LocatorRefreshInterval 续租；进程退出后停止续租，到期由 etcd 删除目录键。
const LocatorLeaseTTL = 2 * time.Minute

// LocatorRefreshInterval owner 续租/回写目录的周期，约为租约的 1/3。
const LocatorRefreshInterval = LocatorLeaseTTL / 3

// Binding 目录中的一条实例房记录。Owner 供进程重启后恢复踢人鉴权。
type Binding struct {
	RoomID   string
	ServerID string
	Owner    string
}

type locatorRecord struct {
	ServerID string `json:"serverId"`
	Owner    string `json:"owner,omitempty"`
	// Revoked 是解绑未能推到 connector 的 uid；这些 uid 的陈旧会话绑定不再授权。
	Revoked []string `json:"revoked,omitempty"`
	// PendingExit 是 Revoked 中由真实 Exit 退组后留下的 uid；只有这些 uid 重试 exit 时可回收空房。
	PendingExit []string `json:"pendingExit,omitempty"`
}

// bindRevocations 是目录项里的撤销绑定状态。
type bindRevocations struct {
	revoked     []string
	pendingExit []string
}

func (b bindRevocations) clone() bindRevocations {
	return bindRevocations{revoked: slices.Clone(b.revoked), pendingExit: slices.Clone(b.pendingExit)}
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

// ownerLease 由 room 进程在写入目录前启动；connector / account 只读，不续租。
type ownerLease interface {
	StartOwner(ctx context.Context) error
}

// ownerRefresher 由存活 owner 周期性续期本进程目录项。
type ownerRefresher interface {
	RefreshOwner(ctx context.Context, serverID string) error
}

func encodeLocatorValue(serverID, owner string, rev bindRevocations) (string, error) {
	raw, err := json.Marshal(locatorRecord{ServerID: serverID, Owner: owner, Revoked: rev.revoked, PendingExit: rev.pendingExit})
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

func parseLocatorRevoked(raw string) bindRevocations {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") {
		return bindRevocations{}
	}
	var rec locatorRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return bindRevocations{}
	}
	return bindRevocations{revoked: rec.Revoked, pendingExit: rec.PendingExit}
}

func roomIDFromLocatorKey(key string) string {
	if !strings.HasPrefix(key, LocatorPrefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(key, LocatorPrefix))
}

type memoryEntry struct {
	Binding
	revoked   bindRevocations
	expiresAt time.Time // 零值表示不过期（单体 Memory 目录）
}

// MemoryLocator 进程内目录，供单体与单测。ttl>0 时模拟集群租约，供过期清理单测。
type MemoryLocator struct {
	mu    sync.Mutex
	rooms map[string]memoryEntry
	ttl   time.Duration
	now   func() time.Time
}

// NewMemoryLocator 创建空的内存目录（不过期）。
func NewMemoryLocator() *MemoryLocator {
	return &MemoryLocator{rooms: make(map[string]memoryEntry), now: time.Now}
}

// NewTTLMemoryLocator 创建带 TTL 的内存目录，模拟集群租约。ttl<=0 时等同 NewMemoryLocator。
func NewTTLMemoryLocator(ttl time.Duration) *MemoryLocator {
	loc := NewMemoryLocator()
	if ttl > 0 {
		loc.ttl = ttl
	}
	return loc
}

func (m *MemoryLocator) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *MemoryLocator) expiredLocked(e memoryEntry, now time.Time) bool {
	return !e.expiresAt.IsZero() && !now.Before(e.expiresAt)
}

func (m *MemoryLocator) purgeExpiredLocked(now time.Time) {
	if m.ttl <= 0 {
		return
	}
	for id, e := range m.rooms {
		if m.expiredLocked(e, now) {
			delete(m.rooms, id)
		}
	}
}

func (m *MemoryLocator) expiryLocked(now time.Time) time.Time {
	if m.ttl <= 0 {
		return time.Time{}
	}
	return now.Add(m.ttl)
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

// PutOwned 登记 roomId → serverId 与房主 uid。TTL 目录会把该项续到 now+ttl。
func (m *MemoryLocator) PutOwned(_ context.Context, roomID, serverID, owner string) error {
	return m.putOwned(roomID, serverID, owner, bindRevocations{}, false)
}

// putRevokedBinds 写入目录项并替换该房的撤销绑定列表。
func (m *MemoryLocator) putRevokedBinds(_ context.Context, roomID, serverID, owner string, revoked bindRevocations) error {
	return m.putOwned(roomID, serverID, owner, revoked, true)
}

// revokedBinds 返回该房的撤销绑定列表。
func (m *MemoryLocator) revokedBinds(_ context.Context, roomID string) (bindRevocations, error) {
	roomID = strings.TrimSpace(roomID)
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.rooms[roomID]
	if !ok || m.expiredLocked(e, m.clock()) {
		return bindRevocations{}, nil
	}
	return e.revoked.clone(), nil
}

func (m *MemoryLocator) putOwned(roomID, serverID, owner string, revoked bindRevocations, replace bool) error {
	roomID = strings.TrimSpace(roomID)
	serverID = strings.TrimSpace(serverID)
	owner = strings.TrimSpace(owner)
	if roomID == "" || serverID == "" {
		return fmt.Errorf("room locator: roomId and serverId required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	m.purgeExpiredLocked(now)
	if !replace {
		revoked = m.rooms[roomID].revoked
	}
	m.rooms[roomID] = memoryEntry{
		Binding:   Binding{RoomID: roomID, ServerID: serverID, Owner: owner},
		revoked:   revoked.clone(),
		expiresAt: m.expiryLocked(now),
	}
	return nil
}

// Lookup 按 roomId 查 owner；未登记或已过期 found=false。
func (m *MemoryLocator) Lookup(ctx context.Context, roomID string) (string, bool, error) {
	sid, _, found, err := m.GetOwned(ctx, roomID)
	return sid, found, err
}

// GetOwned 按 roomId 查 serverId 与房主。过期项删除并视为不存在。
func (m *MemoryLocator) GetOwned(_ context.Context, roomID string) (string, string, bool, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return "", "", false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	e, ok := m.rooms[roomID]
	if !ok {
		return "", "", false, nil
	}
	if m.expiredLocked(e, now) {
		delete(m.rooms, roomID)
		return "", "", false, nil
	}
	if strings.TrimSpace(e.ServerID) == "" {
		return "", "", false, nil
	}
	return e.ServerID, e.Owner, true, nil
}

// PutBinding 写入一条目录记录，允许空 serverId，供单测注入坏键。
func (m *MemoryLocator) PutBinding(b Binding) {
	b.RoomID = strings.TrimSpace(b.RoomID)
	if b.RoomID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	m.rooms[b.RoomID] = memoryEntry{Binding: b, expiresAt: m.expiryLocked(now)}
}

// List 返回当前未过期目录项；过期项就地删除。无法解析 serverId 的键仍返回，供启动时清理。
func (m *MemoryLocator) List(_ context.Context) ([]Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	m.purgeExpiredLocked(now)
	out := make([]Binding, 0, len(m.rooms))
	for _, e := range m.rooms {
		out = append(out, e.Binding)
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

// RefreshOwner 续期该 serverId 下尚未过期的目录项。无 TTL 时为空操作。
func (m *MemoryLocator) RefreshOwner(_ context.Context, serverID string) error {
	serverID = strings.TrimSpace(serverID)
	if m == nil || m.ttl <= 0 || serverID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	m.purgeExpiredLocked(now)
	exp := m.expiryLocked(now)
	for id, e := range m.rooms {
		if e.ServerID == serverID {
			e.expiresAt = exp
			m.rooms[id] = e
		}
	}
	return nil
}

// setNow 注入时钟，供过期单测推进时间。
func (m *MemoryLocator) setNow(now func() time.Time) {
	if m == nil || now == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// EtcdLocator 把 roomId → serverId 写到 etcd，集群各 connector / room 共享。
// room owner 给本进程目录键挂租约并续租；租约到期后键自动消失。
type EtcdLocator struct {
	cli *clientv3.Client

	mu      sync.Mutex
	leaseID clientv3.LeaseID
	owned   map[string]string // 本进程写入的 roomID → 编码值，续租失败后重挂
	// pendingReattach 是换租约后尚未挂到当前租约的 roomID。
	pendingReattach map[string]struct{}
	// uncertain 是写入报错、结果未知且尚未进入 owned 的 roomID → 编码值。
	uncertain map[string]string
	// leaseChanged 唤醒 keepaliveLoop，使其跟随当前租约并补挂未完成的键。
	leaseChanged chan struct{}
	cleanup      *cleanupLayout
	indexed      map[string]struct{}
	// lostGroups 是重挂时发现 Group 索引已被清理的 roomID，等待 Room 丢弃。
	lostGroups map[string]struct{}
	// hasLostGroups 让请求路径无需加锁即可判断是否有待丢弃的房间。
	hasLostGroups atomic.Bool
	// guardedPuts 是换租约时不在 owned 中的已索引房间，下次写入须确认索引仍在。
	guardedPuts  map[string]struct{}
	ownerStarted bool
	keepCancel   context.CancelFunc
	closed       bool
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
	return &EtcdLocator{cli: cli, owned: make(map[string]string)}, nil
}

// StartOwner 由 room 进程调用：申请租约并开始续租。connector / account 不得调用。
func (e *EtcdLocator) StartOwner(ctx context.Context) error {
	if e == nil || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return fmt.Errorf("room locator closed")
	}
	if e.ownerStarted {
		return nil
	}
	if err := e.grantLocked(ctx); err != nil {
		return err
	}
	keepCtx, cancel := context.WithCancel(context.Background())
	e.keepCancel = cancel
	e.ownerStarted = true
	go e.keepaliveLoop(keepCtx)
	return nil
}

func (e *EtcdLocator) grantLocked(ctx context.Context) error {
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := e.cli.Grant(ctx, int64(LocatorLeaseTTL/time.Second))
	if err != nil {
		return fmt.Errorf("room locator lease grant: %w", err)
	}
	e.leaseID = resp.ID
	return nil
}

func (e *EtcdLocator) keepaliveLoop(ctx context.Context) {
	var errLog leaseErrorLog
	e.mu.Lock()
	if e.leaseChanged == nil {
		e.leaseChanged = make(chan struct{}, 1)
	}
	changed := e.leaseChanged
	e.mu.Unlock()
	for {
		if ctx.Err() != nil {
			return
		}
		e.mu.Lock()
		leaseID := e.leaseID
		cli := e.cli
		closed := e.closed
		pending := len(e.pendingReattach) > 0
		e.mu.Unlock()
		if closed || cli == nil || leaseID == 0 {
			return
		}
		streamCtx, stopStream := context.WithCancel(ctx)
		ch, err := cli.KeepAlive(streamCtx, leaseID)
		if err != nil {
			stopStream()
			if !e.recoverLease(ctx, leaseID, &errLog) {
				return
			}
			continue
		}
		// 续租期间继续补挂未完成的目录键，避免只续新租约而漏掉这些键。
		var retry <-chan time.Time
		if pending {
			retry = time.After(0)
		}
		alive := true
		for alive {
			select {
			case <-ctx.Done():
				stopStream()
				return
			case <-changed:
				e.mu.Lock()
				current := e.leaseID
				pending := len(e.pendingReattach) > 0
				e.mu.Unlock()
				if current != leaseID {
					// RefreshOwner 已换租约，改为续当前租约。
					alive = false
				} else if pending && retry == nil {
					retry = time.After(leaseRetryDelay)
				}
			case <-retry:
				retry = nil
				if err := e.retryReattach(ctx); err != nil {
					if ctx.Err() != nil || e.isClosed() {
						stopStream()
						return
					}
					errLog.report(time.Now(), err)
					retry = time.After(leaseRetryDelay)
				} else {
					errLog.reset()
				}
			case ka, ok := <-ch:
				if !ok || ka == nil {
					stopStream()
					if !e.recoverLease(ctx, leaseID, &errLog) {
						return
					}
					alive = false
				}
			}
		}
		stopStream()
	}
}

func (e *EtcdLocator) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

func (e *EtcdLocator) notifyLeaseLocked() {
	select {
	case e.leaseChanged <- struct{}{}:
	default:
	}
}

// recoverLease 重新申请租约并重挂目录键；失败时限频记日志并等待后再返回。
// 返回 false 表示续租循环应退出。
func (e *EtcdLocator) recoverLease(ctx context.Context, stale clientv3.LeaseID, errLog *leaseErrorLog) bool {
	if ctx.Err() != nil {
		return false
	}
	err := e.regrantAndReattach(ctx, stale)
	if err == nil {
		errLog.reset()
		return true
	}
	if ctx.Err() != nil || e.isClosed() {
		return false
	}
	errLog.report(time.Now(), err)
	select {
	case <-ctx.Done():
		return false
	case <-time.After(leaseRetryDelay):
		return true
	}
}

// retryReattach 把尚未挂上的目录键补挂到当前租约。
func (e *EtcdLocator) retryReattach(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	if e.leaseID == 0 {
		return fmt.Errorf("room locator: no lease")
	}
	return e.reattachPendingLocked(ctx)
}

// leaseErrorLog 限制租约恢复失败日志的频率，只由 keepaliveLoop 使用。
type leaseErrorLog struct {
	last       time.Time
	suppressed int
}

func (l *leaseErrorLog) report(now time.Time, err error) {
	if !l.last.IsZero() && now.Sub(l.last) < leaseLogInterval {
		l.suppressed++
		return
	}
	if l.suppressed > 0 {
		obs.Event("room locator lease recovery failed", "error", err.Error(), "suppressed", l.suppressed)
	} else {
		obs.Event("room locator lease recovery failed", "error", err.Error())
	}
	l.last = now
	l.suppressed = 0
}

func (l *leaseErrorLog) reset() {
	*l = leaseErrorLog{}
}

// regrantAndReattach 替换已失效的 stale 租约。若租约已被别处替换，则沿用当前租约。
func (e *EtcdLocator) regrantAndReattach(ctx context.Context, stale clientv3.LeaseID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	if e.leaseID != stale {
		return nil
	}
	if err := e.grantLocked(ctx); err != nil {
		return err
	}
	defer e.notifyLeaseLocked()
	return e.reattachLocked(ctx)
}

func (e *EtcdLocator) reattachLocked(ctx context.Context) error {
	if e.leaseID == 0 || e.cli == nil {
		return fmt.Errorf("room locator: no lease")
	}
	e.adoptUncertainLocked(ctx)
	e.pendingReattach = make(map[string]struct{}, len(e.owned))
	for roomID := range e.owned {
		e.pendingReattach[roomID] = struct{}{}
	}
	for roomID := range e.indexed {
		if _, ok := e.owned[roomID]; !ok {
			if e.guardedPuts == nil {
				e.guardedPuts = make(map[string]struct{})
			}
			e.guardedPuts[roomID] = struct{}{}
		}
	}
	return e.reattachPendingLocked(ctx)
}

// reattachPendingLocked 重挂 pendingReattach 中的键；失败时保留剩余键供重试。
// 值取自当前 owned 图，已删除的键不会被写回。
func (e *EtcdLocator) reattachPendingLocked(ctx context.Context) error {
	for roomID := range e.pendingReattach {
		if val, ok := e.owned[roomID]; ok {
			putCtx, cancel := withLocatorTimeout(ctx)
			err := e.reattachPutLocked(putCtx, roomID, val)
			cancel()
			if err != nil && !errors.Is(err, errGroupLost) {
				return fmt.Errorf("room locator reattach %s: %w", roomID, err)
			}
		}
		delete(e.pendingReattach, roomID)
	}
	return nil
}

// RefreshOwner 对当前租约做一次 KeepAliveOnce；失败则重新申请并重挂本进程键。
func (e *EtcdLocator) RefreshOwner(ctx context.Context, _ string) error {
	if e == nil {
		return fmt.Errorf("room locator closed")
	}
	e.mu.Lock()
	started := e.ownerStarted
	leaseID := e.leaseID
	cli := e.cli
	closed := e.closed
	e.mu.Unlock()
	if closed || cli == nil {
		return fmt.Errorf("room locator closed")
	}
	if !started || leaseID == 0 {
		return nil
	}
	kaCtx, cancel := withLocatorTimeout(ctx)
	_, err := cli.KeepAliveOnce(kaCtx, leaseID)
	cancel()
	if err == nil {
		return nil
	}
	return e.regrantAndReattach(ctx, leaseID)
}

// forgetUnowned 丢掉本进程不再持有的房间的本地目录记录，不改 etcd 中的键。
func (e *EtcdLocator) forgetUnowned(roomID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.uncertain, roomID)
	delete(e.owned, roomID)
	delete(e.pendingReattach, roomID)
	delete(e.indexed, roomID)
	delete(e.guardedPuts, roomID)
}

// errGroupLost 表示该房的 Group 索引已被清理，不得再写回目录。
var errGroupLost = errors.New("room group was cleaned up")

// reattachPutLocked 把目录键写到当前租约。已登记索引的房间只在索引仍在时写入，
// 索引已被清理则放弃该房。
func (e *EtcdLocator) reattachPutLocked(ctx context.Context, roomID, val string) error {
	if _, ok := e.indexed[roomID]; !ok {
		_, err := e.cli.Put(ctx, locatorKey(roomID), val, clientv3.WithLease(e.leaseID))
		return err
	}
	resp, err := e.cli.Txn(ctx).
		If(present(groupIndexKey(roomID))).
		Then(clientv3.OpPut(locatorKey(roomID), val, clientv3.WithLease(e.leaseID))).
		Commit()
	if err != nil {
		return err
	}
	if resp.Succeeded {
		return nil
	}
	e.markGroupLostLocked(roomID)
	return errGroupLost
}

func (e *EtcdLocator) markGroupLostLocked(roomID string) {
	delete(e.owned, roomID)
	delete(e.pendingReattach, roomID)
	delete(e.uncertain, roomID)
	delete(e.indexed, roomID)
	delete(e.guardedPuts, roomID)
	if e.lostGroups == nil {
		e.lostGroups = make(map[string]struct{})
	}
	e.lostGroups[roomID] = struct{}{}
	e.hasLostGroups.Store(true)
}

func (e *EtcdLocator) takeLostGroups() []string {
	if !e.hasLostGroups.Load() {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hasLostGroups.Store(false)
	if len(e.lostGroups) == 0 {
		return nil
	}
	ids := make([]string, 0, len(e.lostGroups))
	for id := range e.lostGroups {
		ids = append(ids, id)
	}
	clear(e.lostGroups)
	return ids
}

// adoptUncertainLocked 在换租约时接管仍指向本进程、结果未知的目录键，避免它们留在旧租约上。
// 读取失败时保留记录，交给下一次续租拍重试恢复。
func (e *EtcdLocator) adoptUncertainLocked(ctx context.Context) {
	for roomID, val := range e.uncertain {
		getCtx, cancel := withLocatorTimeout(ctx)
		resp, err := e.cli.Get(getCtx, locatorKey(roomID))
		cancel()
		if err != nil {
			return
		}
		delete(e.uncertain, roomID)
		if len(resp.Kvs) == 0 {
			continue
		}
		cur := string(resp.Kvs[0].Value)
		want, _ := parseLocatorValue(val)
		if sid, _ := parseLocatorValue(cur); sid == want {
			if e.owned == nil {
				e.owned = make(map[string]string)
			}
			e.owned[roomID] = cur
		}
	}
}

// LocatorOps 集群目录租约、不确定写入与重挂状态（GET /admin/ops）。
type LocatorOps struct {
	OwnerStarted       bool     `json:"owner_started"`
	LeaseID            uint64   `json:"lease_id,omitempty"`
	LeaseTTLSec        int      `json:"lease_ttl_sec"`
	OwnerGoneGraceSec  int      `json:"owner_gone_grace_sec"`
	CleanupIntervalSec int      `json:"cleanup_interval_sec"`
	OwnedRooms         int      `json:"owned_rooms"`
	UncertainRooms     []string `json:"uncertain_rooms,omitempty"`
	PendingReattach    []string `json:"pending_reattach,omitempty"`
	HasLostGroups      bool     `json:"has_lost_groups"`
}

// OpsState 返回本进程 etcd 目录运维快照；只读，不含玩家数据。
func (e *EtcdLocator) OpsState() *LocatorOps {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := &LocatorOps{
		OwnerStarted:       e.ownerStarted,
		OwnedRooms:         len(e.owned),
		HasLostGroups:      e.hasLostGroups.Load(),
		LeaseTTLSec:        int(LocatorLeaseTTL / time.Second),
		OwnerGoneGraceSec:  int(ownerGoneGrace / time.Second),
		CleanupIntervalSec: int(leaseCleanupInterval / time.Second),
	}
	if e.leaseID != 0 {
		out.LeaseID = uint64(e.leaseID)
	}
	if len(e.uncertain) > 0 {
		out.UncertainRooms = sortedStringKeys(e.uncertain)
	}
	if len(e.pendingReattach) > 0 {
		out.PendingReattach = sortedStringKeys(e.pendingReattach)
	}
	return out
}

func sortedStringKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Close 停止续租并关闭客户端。不撤销租约，以便同一 serverId 在窗口内重启后仍能读到目录键。
func (e *EtcdLocator) Close() error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	cancel := e.keepCancel
	e.keepCancel = nil
	cli := e.cli
	e.cli = nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cli == nil {
		return nil
	}
	return cli.Close()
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

func (e *EtcdLocator) ensureOwnerLease(ctx context.Context) error {
	e.mu.Lock()
	started := e.ownerStarted
	e.mu.Unlock()
	if started {
		return nil
	}
	return e.StartOwner(ctx)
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

// PutOwned 写入 roomId 的 serverId 与房主 uid，并挂上本进程租约。
// 保留本进程已写入的撤销绑定列表；重启恢复由 rebindOwned 先读出再用 putRevokedBinds 写回。
func (e *EtcdLocator) PutOwned(ctx context.Context, roomID, serverID, owner string) error {
	return e.putOwned(ctx, roomID, serverID, owner, bindRevocations{}, false)
}

// putRevokedBinds 写入目录项并替换该房的撤销绑定列表，挂本进程租约。
func (e *EtcdLocator) putRevokedBinds(ctx context.Context, roomID, serverID, owner string, revoked bindRevocations) error {
	return e.putOwned(ctx, roomID, serverID, owner, revoked, true)
}

// revokedBinds 读取该房的撤销绑定列表。
func (e *EtcdLocator) revokedBinds(ctx context.Context, roomID string) (bindRevocations, error) {
	if e == nil || e.cli == nil {
		return bindRevocations{}, fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return bindRevocations{}, nil
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := e.cli.Get(ctx, locatorKey(roomID))
	if err != nil {
		return bindRevocations{}, fmt.Errorf("room locator get: %w", err)
	}
	if len(resp.Kvs) == 0 {
		return bindRevocations{}, nil
	}
	return parseLocatorRevoked(string(resp.Kvs[0].Value)), nil
}

func (e *EtcdLocator) putOwned(ctx context.Context, roomID, serverID, owner string, revoked bindRevocations, replace bool) error {
	if e == nil || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	serverID = strings.TrimSpace(serverID)
	owner = strings.TrimSpace(owner)
	if roomID == "" || serverID == "" {
		return fmt.Errorf("room locator: roomId and serverId required")
	}
	if err := e.ensureOwnerLease(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	if e.leaseID == 0 {
		if err := e.grantLocked(ctx); err != nil {
			return err
		}
	}
	putCtx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	if !replace {
		revoked = parseLocatorRevoked(e.owned[roomID])
	}
	val, err := encodeLocatorValue(serverID, owner, revoked)
	if err != nil {
		return fmt.Errorf("room locator encode: %w", err)
	}
	if _, lost := e.lostGroups[roomID]; lost {
		return errGroupLost
	}
	_, pending := e.pendingReattach[roomID]
	_, guarded := e.guardedPuts[roomID]
	if pending || guarded {
		err = e.reattachPutLocked(putCtx, roomID, val)
		if errors.Is(err, errGroupLost) {
			return err
		}
	} else {
		_, err = e.cli.Put(putCtx, locatorKey(roomID), val, clientv3.WithLease(e.leaseID))
	}
	if err != nil {
		if _, ok := e.owned[roomID]; !ok {
			if e.uncertain == nil {
				e.uncertain = make(map[string]string)
			}
			e.uncertain[roomID] = val
		}
		return fmt.Errorf("room locator put: %w", err)
	}
	if e.owned == nil {
		e.owned = make(map[string]string)
	}
	e.owned[roomID] = val
	delete(e.pendingReattach, roomID)
	delete(e.uncertain, roomID)
	delete(e.guardedPuts, roomID)
	return nil
}

// Lookup 读取 roomId 的 owner serverId。租约到期后键已删除，found=false。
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
// 已到期的租约键不会出现在结果中。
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

// Delete 删除 roomId 目录项。etcd 删除成功后才从 owned 图去掉该 roomId，
// 失败时保留，以便租约重挂仍能续上该键；调用方仍看到删除错误。
// 持锁直到 etcd 删除结束，避免 reattach 在成功删除后把键写回。
func (e *EtcdLocator) Delete(ctx context.Context, roomID string) error {
	if e == nil || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	if _, err := e.cli.Delete(ctx, locatorKey(roomID)); err != nil {
		return fmt.Errorf("room locator delete: %w", err)
	}
	if e.owned != nil {
		delete(e.owned, roomID)
	}
	delete(e.pendingReattach, roomID)
	delete(e.uncertain, roomID)
	delete(e.guardedPuts, roomID)
	return nil
}
