package sessionx

import (
	"context"
	"errors"
	"sync"
	"time"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/obs"
	"github.com/topfreegames/pitaya/v3/pkg/modules"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// DefaultRecheckInterval 是 frontend 定期复查在线会话账户状态的间隔。
const DefaultRecheckInterval = 30 * time.Second

const recheckTimeout = 5 * time.Second

func accountRevoked(err error) bool {
	return errors.Is(err, domain.ErrAccountDisabled) || errors.Is(err, domain.ErrAccountNotFound)
}

// kickSession 断开在线会话。frontend 直接关闭连接；集群 backend 经 sys.kick 通知所属 connector。
// 连接关闭后由 frontend 的断线钩子退组。
func kickSession(ctx context.Context, s session.Session, reason error) {
	uid := s.UID()
	if err := s.Kick(ctx); err != nil {
		obs.Event("session kick failed", "uid", uid, "reason", reason.Error(), "error", err.Error())
		return
	}
	obs.Event("session kicked", "uid", uid, "reason", reason.Error())
}

// Rechecker 在 frontend 定期复查已绑定会话，踢掉账户已禁用或缺失的空闲会话。
type Rechecker struct {
	modules.Base
	pool     session.SessionPool
	interval time.Duration

	mu       sync.Mutex
	sessions map[int64]session.Session

	cancel context.CancelFunc
	done   chan struct{}
}

// NewRechecker 在 frontend 会话池上登记绑定与关闭回调。interval<=0 时用 DefaultRecheckInterval。
func NewRechecker(pool session.SessionPool, interval time.Duration) *Rechecker {
	if interval <= 0 {
		interval = DefaultRecheckInterval
	}
	r := &Rechecker{pool: pool, interval: interval, sessions: map[int64]session.Session{}}
	pool.OnAfterSessionBind(r.track)
	pool.OnSessionClose(r.forget)
	SetRecheckTracked(r.trackedCount)
	return r
}

func (r *Rechecker) trackedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions)
}

func (r *Rechecker) track(_ context.Context, s session.Session) error {
	if s == nil || !s.GetIsFrontend() {
		return nil
	}
	r.mu.Lock()
	r.sessions[s.ID()] = s
	r.mu.Unlock()
	return nil
}

func (r *Rechecker) forget(s session.Session) {
	if s == nil {
		return
	}
	r.mu.Lock()
	delete(r.sessions, s.ID())
	r.mu.Unlock()
}

// AfterInit 在 Pitaya 各模块就绪后启动复查循环。
func (r *Rechecker) AfterInit() {
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.done = make(chan struct{})
	go r.loop(ctx)
}

// BeforeShutdown 停止复查循环。
func (r *Rechecker) BeforeShutdown() {
	if r.cancel == nil {
		return
	}
	r.cancel()
	<-r.done
	r.cancel = nil
}

func (r *Rechecker) loop(ctx context.Context) {
	defer close(r.done)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Sweep(ctx)
		}
	}
}

// Sweep 复查一遍当前已绑定的 frontend 会话。遇到查库 / RPC 失败时结束本轮，不踢会话。
func (r *Rechecker) Sweep(ctx context.Context) {
	r.mu.Lock()
	snapshot := make([]session.Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		snapshot = append(snapshot, s)
	}
	r.mu.Unlock()

	checked := 0
	kicked := 0
	for _, s := range snapshot {
		if ctx.Err() != nil {
			return
		}
		uid := s.UID()
		if uid == "" || r.pool.GetSessionByID(s.ID()) == nil {
			r.forget(s)
			continue
		}
		checked++
		checkCtx, cancel := context.WithTimeout(ctx, recheckTimeout)
		err := recheckAccount(checkCtx, uid)
		cancel()
		if err == nil {
			continue
		}
		if !accountRevoked(err) {
			if ctx.Err() == nil {
				obs.Event("session recheck skipped", "uid", uid, "error", err.Error())
				recordRecheckSweep(checked, kicked, true, err.Error())
			}
			return
		}
		kickSession(ctx, s, err)
		kicked++
	}
	recordRecheckSweep(checked, kicked, false, "")
}
