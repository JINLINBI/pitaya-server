package room

import "sync"

// registry 本进程持有的实例房间（权威状态只在 owner 节点）。
type registry struct {
	mu    sync.Mutex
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

// tryPut 在未达 max 时原子登记；已满返回 false。
func (r *registry) tryPut(roomID string, max int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.rooms) >= max {
		return false
	}
	r.rooms[roomID] = struct{}{}
	return true
}

func (r *registry) has(roomID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.rooms[roomID]
	return ok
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
