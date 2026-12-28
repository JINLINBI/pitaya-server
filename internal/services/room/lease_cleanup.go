package room

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// GroupIndexPrefix 记录实例房 Group 的 owner serverId。该键不挂租约，目录键过期后仍可据此判断 owner。
const GroupIndexPrefix = "pitaya/room/group/"

const (
	// leaseCleanupInterval 是后台清理的周期。
	leaseCleanupInterval = LocatorRefreshInterval
	// leaseCleanupBatch 是每轮最多检查的索引键与目录键数量。
	leaseCleanupBatch = 32
	// ownerGoneGrace 是 owner 连续不在服务发现中多久后才清理它留下的 Group 或旧目录键。
	ownerGoneGrace = 2 * LocatorLeaseTTL
	// maxGoneOwners 限制记录的离线 owner 数量。
	maxGoneOwners = 256
)

// cleanupLayout 描述 Pitaya Groups 与服务发现在同一 etcd 中的键布局。
type cleanupLayout struct {
	groupPrefix  string
	serverPrefix string
}

func (l *cleanupLayout) groupKey(roomID string) string {
	return l.groupPrefix + "groups/" + InstanceGroup(roomID)
}

func (l *cleanupLayout) serverKey(serverID string) string {
	return l.serverPrefix + serverID
}

func (l *cleanupLayout) deleteGroupOps(roomID string) []clientv3.Op {
	key := l.groupKey(roomID)
	return []clientv3.Op{
		clientv3.OpDelete(key+"/uids/", clientv3.WithPrefix()),
		clientv3.OpDelete(key),
	}
}

func groupIndexKey(roomID string) string {
	return GroupIndexPrefix + roomID
}

// EnableCleanup 开启实例房 Group 索引与后台清理。须在 Recover 之前调用。
// groupPrefix 与 sdPrefix 是 Pitaya Groups 和服务发现的 etcd 前缀，二者须与目录共用同一 etcd。
func (e *EtcdLocator) EnableCleanup(groupPrefix, sdPrefix, serverType string) {
	if e == nil || serverType == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cleanup = &cleanupLayout{groupPrefix: groupPrefix, serverPrefix: sdPrefix + "servers/" + serverType + "/"}
}

func (e *EtcdLocator) cleanupState() (*clientv3.Client, *cleanupLayout) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.cli == nil || e.cleanup == nil {
		return nil, nil
	}
	return e.cli, e.cleanup
}

func (e *EtcdLocator) indexGroup(ctx context.Context, roomID, serverID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cleanup == nil {
		return nil
	}
	if e.closed || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	if _, lost := e.lostGroups[roomID]; lost {
		return errGroupLost
	}
	if _, ok := e.indexed[roomID]; ok {
		_, pending := e.pendingReattach[roomID]
		_, guarded := e.guardedPuts[roomID]
		if !pending && !guarded {
			return nil
		}
		// 换租约后先确认索引仍在，避免为已清理的房间重建 Group。
		ctx, cancel := withLocatorTimeout(ctx)
		defer cancel()
		resp, err := e.cli.Get(ctx, groupIndexKey(roomID), clientv3.WithCountOnly())
		if err != nil {
			return fmt.Errorf("room group index get: %w", err)
		}
		if resp.Count == 0 {
			e.markGroupLostLocked(roomID)
			return errGroupLost
		}
		return nil
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	if _, err := e.cli.Put(ctx, groupIndexKey(roomID), serverID); err != nil {
		return fmt.Errorf("room group index put: %w", err)
	}
	if e.indexed == nil {
		e.indexed = make(map[string]struct{})
	}
	e.indexed[roomID] = struct{}{}
	return nil
}

func (e *EtcdLocator) unindexGroup(ctx context.Context, roomID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cleanup == nil {
		return nil
	}
	delete(e.indexed, roomID)
	delete(e.guardedPuts, roomID)
	if e.closed || e.cli == nil {
		return fmt.Errorf("room locator closed")
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	if _, err := e.cli.Delete(ctx, groupIndexKey(roomID)); err != nil {
		return fmt.Errorf("room group index delete: %w", err)
	}
	return nil
}

func (r *Room) cleanupLocator() *EtcdLocator {
	loc, _ := r.loc.(*EtcdLocator)
	return loc
}

// indexInstanceGroup 在创建 Group 前记下 owner，使目录键过期后仍能识别该 Group 的归属。
func (r *Room) indexInstanceGroup(ctx context.Context, roomID, serverID string) error {
	if loc := r.cleanupLocator(); loc != nil {
		err := loc.indexGroup(ctx, roomID, serverID)
		if errors.Is(err, errGroupLost) {
			r.dropLostRooms()
		}
		return err
	}
	return nil
}

func (r *Room) unindexInstanceGroup(ctx context.Context, op, roomID string) {
	if loc := r.cleanupLocator(); loc != nil {
		if err := loc.unindexGroup(ctx, roomID); err != nil {
			log.Printf("room: %s delete group index %s failed: %v", op, roomID, err)
		}
	}
}

// leaseCleanup 管理后台清理循环。除生命周期字段外，其余字段只由清理循环访问。
type leaseCleanup struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool

	indexCursor  string
	legacyCursor string
	goneSince    map[string]goneOwner
	lastSweep    time.Time
	lastLog      time.Time
}

type goneOwner struct {
	since, seen time.Time
}

func (r *Room) startLeaseCleanup() {
	loc := r.cleanupLocator()
	if loc == nil || r.app == nil {
		return
	}
	if cli, _ := loc.cleanupState(); cli == nil {
		return
	}
	c := &r.leaseCleanup
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil || c.stopped {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.cancel, c.done = cancel, done
	go func() {
		defer close(done)
		ticker := time.NewTicker(leaseCleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.sweepLeaseLeftovers(ctx, loc, time.Now())
			}
		}
	}()
}

func (r *Room) stopLeaseCleanup() {
	c := &r.leaseCleanup
	c.mu.Lock()
	c.stopped = true
	cancel, done := c.cancel, c.done
	c.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// sweepLeaseLeftovers 执行一轮有界清理。任何错误都结束本轮并重新计算 owner 离线时长。
func (r *Room) sweepLeaseLeftovers(ctx context.Context, loc *EtcdLocator, now time.Time) {
	c := &r.leaseCleanup
	if !c.lastSweep.IsZero() && now.Sub(c.lastSweep) > 2*leaseCleanupInterval {
		clear(c.goneSince)
	}
	c.lastSweep = now
	if err := r.sweepOnce(ctx, loc, now); err != nil {
		clear(c.goneSince)
		if ctx.Err() == nil && (c.lastLog.IsZero() || now.Sub(c.lastLog) >= leaseLogInterval) {
			c.lastLog = now
			log.Printf("room: lease cleanup failed: %v", err)
		}
	}
}

func (r *Room) sweepOnce(ctx context.Context, loc *EtcdLocator, now time.Time) error {
	cli, layout := loc.cleanupState()
	if cli == nil {
		return fmt.Errorf("room locator closed")
	}
	c := &r.leaseCleanup
	self := r.app.GetServerID()

	live, err := liveServers(ctx, cli, layout)
	if err != nil {
		return err
	}
	if !live[self] {
		// 本进程不在服务发现中时无法可靠判断其它 owner。
		clear(c.goneSince)
		return nil
	}
	for id := range c.goneSince {
		if live[id] {
			delete(c.goneSince, id)
		}
	}
	s := &cleanupSweep{r: r, loc: loc, cli: cli, layout: layout, self: self, live: live, now: now}

	index, next, err := scanPage(ctx, cli, GroupIndexPrefix, c.indexCursor)
	if err != nil {
		return err
	}
	for _, kv := range index {
		if err := s.sweepIndex(ctx, kv); err != nil {
			return err
		}
	}
	c.indexCursor = next

	dir, next, err := scanPage(ctx, cli, LocatorPrefix, c.legacyCursor)
	if err != nil {
		return err
	}
	for _, kv := range dir {
		if kv.Lease != 0 {
			continue
		}
		if err := s.sweepLegacy(ctx, kv); err != nil {
			return err
		}
	}
	c.legacyCursor = next
	return nil
}

func liveServers(ctx context.Context, cli *clientv3.Client, layout *cleanupLayout) (map[string]bool, error) {
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := cli.Get(ctx, layout.serverPrefix, clientv3.WithPrefix(), clientv3.WithKeysOnly())
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	live := make(map[string]bool, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		live[strings.TrimPrefix(string(kv.Key), layout.serverPrefix)] = true
	}
	return live, nil
}

// scanPage 从 cursor 之后读取至多 leaseCleanupBatch 个键；读到末尾时返回空 cursor。
func scanPage(ctx context.Context, cli *clientv3.Client, prefix, cursor string) ([]*mvccpb.KeyValue, string, error) {
	start := prefix
	if cursor != "" {
		start = cursor + "\x00"
	}
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := cli.Get(ctx, start, clientv3.WithRange(clientv3.GetPrefixRangeEnd(prefix)), clientv3.WithLimit(leaseCleanupBatch))
	if err != nil {
		return nil, "", fmt.Errorf("scan %s: %w", prefix, err)
	}
	if !resp.More || len(resp.Kvs) == 0 {
		return resp.Kvs, "", nil
	}
	return resp.Kvs, string(resp.Kvs[len(resp.Kvs)-1].Key), nil
}

type cleanupSweep struct {
	r      *Room
	loc    *EtcdLocator
	cli    *clientv3.Client
	layout *cleanupLayout
	self   string
	live   map[string]bool
	now    time.Time
}

// ownerGone 报告 owner 是否已连续离线超过 ownerGoneGrace。
func (s *cleanupSweep) ownerGone(serverID string) bool {
	if s.live[serverID] {
		return false
	}
	c := &s.r.leaseCleanup
	if c.goneSince == nil {
		c.goneSince = make(map[string]goneOwner)
	}
	g, ok := c.goneSince[serverID]
	if !ok {
		if len(c.goneSince) >= maxGoneOwners {
			// 只淘汰很久没有再遇到的记录，避免同时离线的 owner 互相挤掉。
			stale := ""
			for id, o := range c.goneSince {
				if s.now.Sub(o.seen) > ownerGoneGrace && (stale == "" || o.seen.Before(c.goneSince[stale].seen)) {
					stale = id
				}
			}
			if stale == "" {
				return false
			}
			delete(c.goneSince, stale)
		}
		c.goneSince[serverID] = goneOwner{since: s.now, seen: s.now}
		return false
	}
	g.seen = s.now
	c.goneSince[serverID] = g
	return s.now.Sub(g.since) >= ownerGoneGrace
}

func validCleanupID(id string) bool {
	return id != "" && !strings.Contains(id, "/")
}

func absent(key string) clientv3.Cmp {
	return clientv3.Compare(clientv3.CreateRevision(key), "=", 0)
}

func present(key string) clientv3.Cmp {
	return clientv3.Compare(clientv3.CreateRevision(key), ">", 0)
}

func unchanged(kv *mvccpb.KeyValue) clientv3.Cmp {
	return clientv3.Compare(clientv3.ModRevision(string(kv.Key)), "=", kv.ModRevision)
}

func (s *cleanupSweep) commit(ctx context.Context, conds []clientv3.Cmp, ops []clientv3.Op) (bool, error) {
	ctx, cancel := withLocatorTimeout(ctx)
	defer cancel()
	resp, err := s.cli.Txn(ctx).If(conds...).Then(ops...).Commit()
	if err != nil {
		return false, err
	}
	return resp.Succeeded, nil
}

func (s *cleanupSweep) sweepIndex(ctx context.Context, kv *mvccpb.KeyValue) error {
	roomID := strings.TrimPrefix(string(kv.Key), GroupIndexPrefix)
	owner := strings.TrimSpace(string(kv.Value))
	if !validCleanupID(roomID) || !validCleanupID(owner) {
		return nil
	}
	conds := []clientv3.Cmp{unchanged(kv), absent(locatorKey(roomID)), present(s.layout.serverKey(s.self))}
	ops := append(s.layout.deleteGroupOps(roomID), clientv3.OpDelete(string(kv.Key)))

	if owner == s.self {
		return s.sweepOwnIndex(ctx, roomID, conds, ops)
	}
	if s.live[owner] {
		return nil
	}
	getCtx, cancel := withLocatorTimeout(ctx)
	resp, err := s.cli.Get(getCtx, locatorKey(roomID), clientv3.WithCountOnly())
	cancel()
	if err != nil {
		return fmt.Errorf("get %s: %w", roomID, err)
	}
	if resp.Count > 0 || !s.ownerGone(owner) {
		return nil
	}
	conds = append(conds, absent(s.layout.serverKey(owner)))
	deleted, err := s.commit(ctx, conds, ops)
	if err != nil {
		return fmt.Errorf("delete group %s: %w", roomID, err)
	}
	if deleted {
		log.Printf("room: deleted leftover group %s of gone owner %s", InstanceGroup(roomID), owner)
	}
	return nil
}

// sweepOwnIndex 清理本 serverId 留下、但本进程已不再持有的 Group。
func (s *cleanupSweep) sweepOwnIndex(ctx context.Context, roomID string, conds []clientv3.Cmp, ops []clientv3.Op) error {
	r := s.r
	if r.owned.has(roomID) {
		return nil
	}
	r.instMu.Lock()
	defer r.instMu.Unlock()
	if r.owned.has(roomID) {
		return nil
	}
	if _, retrying := r.rebindRetry[roomID]; retrying {
		return nil
	}
	s.loc.mu.Lock()
	defer s.loc.mu.Unlock()
	if s.loc.closed {
		return fmt.Errorf("room locator closed")
	}
	if _, ok := s.loc.owned[roomID]; ok {
		return nil
	}
	if _, ok := s.loc.uncertain[roomID]; ok {
		return nil
	}
	deleted, err := s.commit(ctx, conds, ops)
	if err != nil {
		return fmt.Errorf("delete group %s: %w", roomID, err)
	}
	if deleted {
		delete(s.loc.indexed, roomID)
		delete(s.loc.guardedPuts, roomID)
		log.Printf("room: deleted leftover group %s", InstanceGroup(roomID))
	}
	return nil
}

// sweepLegacy 删除 owner 已长期离线、且未挂租约的旧目录键及其 Group。
func (s *cleanupSweep) sweepLegacy(ctx context.Context, kv *mvccpb.KeyValue) error {
	roomID := strings.TrimPrefix(string(kv.Key), LocatorPrefix)
	owner, _ := parseLocatorValue(string(kv.Value))
	if !validCleanupID(roomID) || !validCleanupID(owner) || owner == s.self || !s.ownerGone(owner) {
		return nil
	}
	key := string(kv.Key)
	conds := []clientv3.Cmp{
		unchanged(kv),
		clientv3.Compare(clientv3.LeaseValue(key), "=", 0),
		absent(s.layout.serverKey(owner)),
		present(s.layout.serverKey(s.self)),
	}
	ops := append(s.layout.deleteGroupOps(roomID), clientv3.OpDelete(key), clientv3.OpDelete(groupIndexKey(roomID)))
	deleted, err := s.commit(ctx, conds, ops)
	if err != nil {
		return fmt.Errorf("delete legacy %s: %w", roomID, err)
	}
	if deleted {
		log.Printf("room: deleted legacy directory key %s of gone owner %s", roomID, owner)
	}
	return nil
}
