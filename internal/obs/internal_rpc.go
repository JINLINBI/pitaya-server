package obs

import (
	"strings"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

var internalRPCRoutes = map[string]string{
	"account.account.checkbind":       "checkbind",
	"account.checkbind":               "checkbind",
	"connector.session.clearinstbind": "clearinstbind",
	"session.clearinstbind":           "clearinstbind",
	"room.bind.check":                 "bind_check",
	"bind.check":                      "bind_check",
}

var (
	internalRPCErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "pitaya_internal_rpc_errors_total",
		Help: "指定内部 RPC 路由 handler 或传输失败的次数",
	}, []string{"route"})
	internalRPCSnap atomic.Pointer[map[string]uint64]
	cfgDiskPending  atomic.Bool
)

func init() {
	m := make(map[string]uint64)
	internalRPCSnap.Store(&m)
}

// SetCfgDiskPending 由配置管理器更新，驱动 pitaya_cfg_disk_pending。
func SetCfgDiskPending(pending bool) {
	cfgDiskPending.Store(pending)
}

func noteInternalRPC(route string) {
	label, ok := internalRPCRoutes[normalizeRoute(route)]
	if !ok {
		return
	}
	internalRPCErrors.WithLabelValues(label).Inc()
	for {
		old := internalRPCSnap.Load()
		next := make(map[string]uint64, len(*old)+1)
		for k, v := range *old {
			next[k] = v
		}
		next[label] = next[label] + 1
		if internalRPCSnap.CompareAndSwap(old, &next) {
			return
		}
	}
}

// InternalRPCErrorSnapshot 返回内部 RPC 失败计数副本（GET /admin/ops）。
func InternalRPCErrorSnapshot() map[string]uint64 {
	cur := internalRPCSnap.Load()
	if cur == nil || len(*cur) == 0 {
		return nil
	}
	out := make(map[string]uint64, len(*cur))
	for k, v := range *cur {
		out[k] = v
	}
	return out
}

func normalizeRoute(route string) string {
	route = strings.TrimSpace(route)
	parts := strings.Split(route, ".")
	if len(parts) >= 3 {
		return parts[len(parts)-3] + "." + parts[len(parts)-2] + "." + parts[len(parts)-1]
	}
	return route
}

func isInternalRPCRoute(route string) bool {
	_, ok := internalRPCRoutes[normalizeRoute(route)]
	return ok
}