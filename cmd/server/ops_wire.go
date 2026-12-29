package main

import (
	"github.com/JINLINBI/pitaya-server/internal/bootstrap"
	"github.com/JINLINBI/pitaya-server/internal/health"
	"github.com/JINLINBI/pitaya-server/internal/obs"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
)

type opsParts struct {
	room *room.Room
	loc  *room.EtcdLocator
}

func attachOpsReader(hs *health.Server, platform *bootstrap.Platform, parts opsParts) {
	hs.SetOpsReader(func() any {
		out := map[string]any{}
		if platform != nil && platform.Cfg != nil {
			out["cfg"] = platform.Cfg.OpsState()
		}
		if parts.room != nil {
			out["room"] = parts.room.OpsState()
		} else if parts.loc != nil {
			if st := parts.loc.OpsState(); st != nil {
				out["locator"] = st
			}
		}
		if snap := sessionx.RecheckOpsSnapshot(); snap.TrackedSessions > 0 || !snap.LastSweepAt.IsZero() {
			out["session_recheck"] = snap
		}
		if rpc := obs.InternalRPCErrorSnapshot(); len(rpc) > 0 {
			out["internal_rpc_errors"] = rpc
		}
		return out
	})
}