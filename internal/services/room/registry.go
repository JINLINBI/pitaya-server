package room

import "sync"

// registry 本进程持有的实例房间（权威状态只在 owner 节点）。
type registry struct {
	mu    sync.RWMutex
	rooms map[string]struct{}
}

func newRegistry() *registry {
	return &registry{rooms: make(map[string]struct{})}
}

func (r *registry) put(roomID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rooms[roomID] = struct{}{}
}

func (r *registry) has(roomID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.rooms[roomID]
	return ok
}

func (r *registry) remove(roomID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rooms, roomID)
}
