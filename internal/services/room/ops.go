package room

// RoomOps 是 room 进程的运维快照（GET /admin/ops）。
type RoomOps struct {
	InstRooms         int         `json:"inst_rooms"`
	BoundPlayers      int         `json:"bound_players"`
	LeftoverMembers   int         `json:"leftover_members"`
	LeftoverRetryHold bool        `json:"leftover_retry_pending"`
	RebindPending     int         `json:"rebind_pending,omitempty"`
	Locator           *LocatorOps `json:"locator,omitempty"`
}

// OpsState 汇总本进程实例房与目录状态；不含会话明细。
func (r *Room) OpsState() RoomOps {
	if r == nil {
		return RoomOps{}
	}
	r.instMu.Lock()
	bound := len(r.uidRoom)
	rebind := len(r.rebindRetry)
	r.instMu.Unlock()

	r.leftoverRetry.mu.Lock()
	leftoverHold := r.leftoverRetry.resumeAfter != nil
	r.leftoverRetry.mu.Unlock()

	out := RoomOps{
		InstRooms:         r.owned.len(),
		BoundPlayers:      bound,
		LeftoverMembers:   len(r.owned.allLeftovers()),
		LeftoverRetryHold: leftoverHold,
		RebindPending:     rebind,
	}
	if el, ok := r.loc.(*EtcdLocator); ok {
		out.Locator = el.OpsState()
	}
	return out
}