package sessionx

import (
	"sync"
	"sync/atomic"
	"time"
)

// RecheckOps 是 frontend 会话复查运维快照。
type RecheckOps struct {
	TrackedSessions int       `json:"tracked_sessions"`
	LastSweepAt     time.Time `json:"last_sweep_at,omitempty"`
	LastChecked     int       `json:"last_checked"`
	LastKicked      int       `json:"last_kicked"`
	LastSkipped     bool      `json:"last_skipped,omitempty"`
	LastSkipReason  string    `json:"last_skip_reason,omitempty"`
	TotalKicked     uint64    `json:"total_kicked"`
	TotalSkipped    uint64    `json:"total_skipped"`
}

var recheckStats struct {
	mu           sync.Mutex
	lastAt       time.Time
	lastChecked  int
	lastKicked   int
	lastSkipped  bool
	lastSkip     string
	totalKicked  atomic.Uint64
	totalSkipped atomic.Uint64
	tracked      func() int
}

// SetRecheckTracked 设置当前跟踪会话数的读取器（由 Rechecker 注册）。
func SetRecheckTracked(fn func() int) {
	recheckStats.mu.Lock()
	recheckStats.tracked = fn
	recheckStats.mu.Unlock()
}

func recordRecheckSweep(checked, kicked int, skipped bool, skipReason string) {
	recheckStats.mu.Lock()
	recheckStats.lastAt = time.Now()
	recheckStats.lastChecked = checked
	recheckStats.lastKicked = kicked
	recheckStats.lastSkipped = skipped
	recheckStats.lastSkip = skipReason
	recheckStats.mu.Unlock()
	if kicked > 0 {
		recheckStats.totalKicked.Add(uint64(kicked))
	}
	if skipped {
		recheckStats.totalSkipped.Add(1)
	}
}

// RecheckOpsSnapshot 返回会话复查累计与上一轮结果。
func RecheckOpsSnapshot() RecheckOps {
	recheckStats.mu.Lock()
	defer recheckStats.mu.Unlock()
	out := RecheckOps{
		LastSweepAt:    recheckStats.lastAt,
		LastChecked:    recheckStats.lastChecked,
		LastKicked:     recheckStats.lastKicked,
		LastSkipped:    recheckStats.lastSkipped,
		LastSkipReason: recheckStats.lastSkip,
		TotalKicked:    recheckStats.totalKicked.Load(),
		TotalSkipped:   recheckStats.totalSkipped.Load(),
	}
	if recheckStats.tracked != nil {
		out.TrackedSessions = recheckStats.tracked()
	}
	return out
}