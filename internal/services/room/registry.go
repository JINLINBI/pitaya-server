package room

import (
	"slices"
	"sync"
	"time"
)

// roomMeta 本进程实例房权威元数据；owner 为创建者 uid，供踢人鉴权。
// revoked 记录解绑未能推到 connector 的 uid；值为 true 表示由真实 Exit 退组后留下。
// leftovers 记录失败回滚后仍留在 Group 里的 uid，只保存在 owner 内存。
type roomMeta struct {
	owner   string
	revoked map[string]bool
	// 值为上次记录补退失败日志的时间。
	leftovers map[string]time.Time
	// pendingKicks 记录已退组但尚未完成的 kick，只保存在 owner 内存。
	pendingKicks map[string]pendingKick
}

// pendingKick 是半完成 kick 的进度。
type pendingKick struct {
	// bindCleared 表示目标绑定已清掉，重试只需继续取成员列表并推送。
	bindCleared bool
	// reentered 表示目标在这次 kick 完成前已成功重新进房。
	reentered bool
	// seq 是登记顺序，超出上限时淘汰最早的一条。
	seq uint64
}

func (r *registry) pendingKick(roomID, uid string) (pendingKick, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.rooms[roomID].pendingKicks[uid]
	return k, ok
}

// startPendingKick 为刚退组的目标登记新的 kick 进度。每间房最多保留 limit 条，超出时淘汰最早登记的。
func (r *registry) startPendingKick(roomID, uid string, limit int) pendingKick {
	r.mu.Lock()
	defer r.mu.Unlock()
	meta, ok := r.rooms[roomID]
	if !ok {
		return pendingKick{}
	}
	if meta.pendingKicks == nil {
		meta.pendingKicks = make(map[string]pendingKick)
	}
	delete(meta.pendingKicks, uid)
	limit = max(limit, 1)
	var newest uint64
	for _, k := range meta.pendingKicks {
		newest = max(newest, k.seq)
	}
	for len(meta.pendingKicks) >= limit {
		var oldest string
		var oldestSeq uint64
		for id, k := range meta.pendingKicks {
			if oldestSeq == 0 || k.seq < oldestSeq {
				oldest, oldestSeq = id, k.seq
			}
		}
		delete(meta.pendingKicks, oldest)
	}
	k := pendingKick{seq: newest + 1}
	meta.pendingKicks[uid] = k
	r.rooms[roomID] = meta
	return k
}

// markPendingKickBindCleared 记下目标绑定已清掉。
func (r *registry) markPendingKickBindCleared(roomID, uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kicks := r.rooms[roomID].pendingKicks
	if k, ok := kicks[uid]; ok {
		k.bindCleared = true
		kicks[uid] = k
	}
}

func (r *registry) dropPendingKick(roomID, uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rooms[roomID].pendingKicks, uid)
}

// markKickTargetReentered 让半完成的 kick 失效，避免重试把它当作旧进度继续。
func (r *registry) markKickTargetReentered(roomID, uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kicks := r.rooms[roomID].pendingKicks
	if k, ok := kicks[uid]; ok {
		k.reentered = true
		kicks[uid] = k
	}
}

// registry 本进程持有的实例房间（权威状态只在 owner 节点）。
type registry struct {
	mu    sync.Mutex
	rooms map[string]roomMeta
}

func newRegistry() *registry {
	return &registry{rooms: make(map[string]roomMeta)}
}

func (r *registry) put(roomID, owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev := r.rooms[roomID]
	r.rooms[roomID] = roomMeta{owner: owner, revoked: prev.revoked, leftovers: prev.leftovers, pendingKicks: prev.pendingKicks}
}

func (r *registry) addLeftover(roomID, uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	meta, ok := r.rooms[roomID]
	if !ok {
		return
	}
	if meta.leftovers == nil {
		meta.leftovers = make(map[string]time.Time)
	}
	if _, exists := meta.leftovers[uid]; !exists {
		meta.leftovers[uid] = time.Time{}
	}
	r.rooms[roomID] = meta
}

// allowLeftoverLog 限制同一 leftover 成员的失败日志频率。
func (r *registry) allowLeftoverLog(roomID, uid string, now time.Time, every time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	leftovers := r.rooms[roomID].leftovers
	last, ok := leftovers[uid]
	if !ok || (!last.IsZero() && now.Sub(last) < every) {
		return false
	}
	leftovers[uid] = now
	return true
}

func (r *registry) withoutLeftovers(roomID string, members []string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	leftovers := r.rooms[roomID].leftovers
	if len(leftovers) == 0 {
		return members
	}
	out := make([]string, 0, len(members))
	for _, uid := range members {
		if _, ok := leftovers[uid]; !ok {
			out = append(out, uid)
		}
	}
	return out
}

func (r *registry) dropLeftover(roomID, uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rooms[roomID].leftovers, uid)
}

func (r *registry) isLeftover(roomID, uid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.rooms[roomID].leftovers[uid]
	return ok
}

func (r *registry) hasLeftovers(roomID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.rooms[roomID].leftovers) > 0
}

type leftoverMember struct {
	roomID string
	uid    string
}

func (r *registry) allLeftovers() []leftoverMember {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []leftoverMember
	for roomID, meta := range r.rooms {
		for uid := range meta.leftovers {
			out = append(out, leftoverMember{roomID: roomID, uid: uid})
		}
	}
	return out
}

func (r *registry) isRevoked(roomID, uid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.rooms[roomID].revoked[uid]
	return ok
}

func (r *registry) isPendingExit(roomID, uid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rooms[roomID].revoked[uid]
}

// revoke 记录撤销；已有的真实 Exit 标记不会被后续普通撤销覆盖。
func (r *registry) revoke(roomID, uid string, pendingExit bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	meta, ok := r.rooms[roomID]
	if !ok {
		return
	}
	if meta.revoked == nil {
		meta.revoked = make(map[string]bool)
	}
	meta.revoked[uid] = meta.revoked[uid] || pendingExit
	r.rooms[roomID] = meta
}

func (r *registry) unrevoke(roomID, uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rooms[roomID].revoked, uid)
}

func (r *registry) revocations(roomID string) bindRevocations {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out bindRevocations
	for uid, pendingExit := range r.rooms[roomID].revoked {
		out.revoked = append(out.revoked, uid)
		if pendingExit {
			out.pendingExit = append(out.pendingExit, uid)
		}
	}
	slices.Sort(out.revoked)
	slices.Sort(out.pendingExit)
	return out
}

// tryPut 在未达 max 时原子登记；已满返回 false。
func (r *registry) tryPut(roomID, owner string, max int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.rooms) >= max {
		return false
	}
	r.rooms[roomID] = roomMeta{owner: owner}
	return true
}

func (r *registry) has(roomID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.rooms[roomID]
	return ok
}

func (r *registry) owner(roomID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rooms[roomID].owner
}

func (r *registry) remove(roomID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rooms, roomID)
}

func (r *registry) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.rooms)
}

func (r *registry) ids() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.rooms))
	for id := range r.rooms {
		out = append(out, id)
	}
	return out
}
