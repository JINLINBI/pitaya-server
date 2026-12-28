// Package drain 在 SIGTERM 时停止新工作并等待进行中的 handler。
package drain

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/acceptor"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	pcontext "github.com/topfreegames/pitaya/v3/pkg/context"
	"github.com/topfreegames/pitaya/v3/pkg/pipeline"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// ErrDraining 新请求在排空期间被拒绝。
var ErrDraining = errors.New("server draining")

// Gate 跟踪排空状态与进行中的 handler 数。
type Gate struct {
	draining atomic.Bool
	inflight atomic.Int64
	timeout  time.Duration
}

// New 创建排空门闩；timeout<=0 时用 15s。
func New(timeout time.Duration) *Gate {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Gate{timeout: timeout}
}

// Timeout 返回等待上限。
func (g *Gate) Timeout() time.Duration {
	if g == nil || g.timeout <= 0 {
		return 15 * time.Second
	}
	return g.timeout
}

// Begin 标记开始排空：之后新请求被拒绝。
func (g *Gate) Begin() {
	if g != nil {
		g.draining.Store(true)
	}
}

// Draining 是否已开始排空。
func (g *Gate) Draining() bool {
	return g != nil && g.draining.Load()
}

// Inflight 当前进行中的 handler 数。
func (g *Gate) Inflight() int64 {
	if g == nil {
		return 0
	}
	return g.inflight.Load()
}

// Wait 等到 inflight 归零或 ctx 结束。
func (g *Gate) Wait(ctx context.Context) error {
	if g == nil {
		return nil
	}
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		if g.inflight.Load() == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

type inflightKey struct{}

// Attach 在 builder 上挂排空钩子（Build 前调用）。
func Attach(builder *pitaya.Builder, g *Gate) {
	if builder == nil || g == nil {
		return
	}
	before, after := hooks(g)
	if builder.HandlerHooks != nil {
		builder.HandlerHooks.BeforeHandler.PushBack(before)
		builder.HandlerHooks.AfterHandler.PushBack(after)
	}
	if builder.RemoteHooks != nil {
		builder.RemoteHooks.BeforeHandler.PushBack(remoteBefore(g, before))
		builder.RemoteHooks.AfterHandler.PushBack(after)
	}
}

// clearInstBindRoute 是 room.kick 请 connector 清目标会话实例房绑定的内部 RPC。
const clearInstBindRoute = "session.clearinstbind"

// remoteBefore 排空期间仍放行 sys.pushsession 和 connector.session.clearinstbind，
// 让进行中的 backend 操作能把会话状态同步回 connector。
func remoteBefore(g *Gate, before pipeline.HandlerTempl) pipeline.HandlerTempl {
	return func(ctx context.Context, in interface{}) (context.Context, interface{}, error) {
		if g.Draining() && isSessionSync(ctx) {
			g.inflight.Add(1)
			return context.WithValue(ctx, inflightKey{}, true), in, nil
		}
		return before(ctx, in)
	}
}

func isSessionSync(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	raw, _ := pcontext.GetFromPropagateCtx(ctx, constants.RouteKey).(string)
	parts := strings.Split(raw, ".")
	if len(parts) == 3 {
		parts = parts[1:]
	}
	if len(parts) != 2 {
		return false
	}
	route := parts[0] + "." + parts[1]
	return route == constants.SessionPushRoute || route == clearInstBindRoute
}

func hooks(g *Gate) (pipeline.HandlerTempl, pipeline.AfterHandlerTempl) {
	before := func(ctx context.Context, in interface{}) (context.Context, interface{}, error) {
		if g.Draining() {
			return ctx, in, pitaya.Error(ErrDraining, "PIT-DRAIN", map[string]string{"reason": "server draining"})
		}
		g.inflight.Add(1)
		return context.WithValue(ctx, inflightKey{}, true), in, nil
	}
	after := func(ctx context.Context, out interface{}, err error) (interface{}, error) {
		if ctx != nil {
			if v, ok := ctx.Value(inflightKey{}).(bool); ok && v {
				g.inflight.Add(-1)
			}
		}
		return out, err
	}
	return before, after
}

// Hold 作为 Pitaya SessionModule：排空未完成前阻止 Start 立刻退出。
type Hold struct {
	gate     *Gate
	acceptor acceptor.Acceptor
	pool     session.SessionPool
	done     atomic.Bool
}

// NewHold 创建排空占位模块。acceptor / pool 可为 nil（backend）。
func NewHold(g *Gate, acc acceptor.Acceptor, pool session.SessionPool) *Hold {
	return &Hold{gate: g, acceptor: acc, pool: pool}
}

func (h *Hold) Init() error     { return nil }
func (h *Hold) AfterInit()      {}
func (h *Hold) BeforeShutdown() {}
func (h *Hold) Shutdown() error { return nil }

// StartSessionDraining 由 Pitaya 在 SIGTERM 且 drain 开启时调用。
func (h *Hold) StartSessionDraining() {
	if h == nil || h.gate == nil {
		return
	}
	h.gate.Begin()
	if h.acceptor != nil {
		h.acceptor.Stop()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), h.gate.Timeout())
		defer cancel()
		_ = h.gate.Wait(ctx)
		if h.pool != nil {
			h.pool.CloseAll()
		}
		h.done.Store(true)
	}()
}

// SessionCount 排空完成前保持 >0，让 Pitaya 等到 in-flight 结束或超时。
func (h *Hold) SessionCount() int64 {
	if h == nil || h.gate == nil {
		return 0
	}
	if h.done.Load() {
		return 0
	}
	if h.gate.Draining() {
		return h.gate.Inflight() + 1
	}
	// 尚未收到 SIGTERM：不占用 drain 计数。
	return 0
}
