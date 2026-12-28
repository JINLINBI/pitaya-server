package room

import (
	"slices"
	"sync"
)

// roomMeta 本进程实例房权威元数据；owner 为创建者 uid，供踢人鉴权。
// revoked 记录解绑未能推到 connector 的 uid；值为 true 表示由真实 Exit 退组后留下。
type roomMeta struct {
	owner   string
	revoked map[string]bool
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
	r.rooms[roomID] = roomMeta{owner: owner, revoked: r.rooms[roomID].revoked}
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
