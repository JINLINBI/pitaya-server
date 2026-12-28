package drain

import (
	"context"
	"errors"
	"testing"
	"time"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	pcontext "github.com/topfreegames/pitaya/v3/pkg/context"
	"github.com/topfreegames/pitaya/v3/pkg/pipeline"
)

func TestGateRejectsAfterBegin(t *testing.T) {
	g := New(time.Second)
	before, after := hooks(g)
	ctx := context.Background()
	ctx, _, err := before(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g.Inflight() != 1 {
		t.Fatalf("inflight=%d", g.Inflight())
	}
	if _, err := after(ctx, "ok", nil); err != nil {
		t.Fatal(err)
	}
	if g.Inflight() != 0 {
		t.Fatalf("after inflight=%d", g.Inflight())
	}

	g.Begin()
	_, _, err = before(context.Background(), nil)
	if err == nil {
		t.Fatal("want draining error")
	}
	if !errors.Is(err, ErrDraining) && err.Error() != ErrDraining.Error() {
		// pitaya.Error 包装后 Error() 仍是原文
		if err.Error() != "server draining" {
			t.Fatalf("got %v", err)
		}
	}
}

func TestWaitReturnsWhenIdle(t *testing.T) {
	g := New(time.Second)
	g.inflight.Store(1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		g.inflight.Store(0)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestWaitTimeout(t *testing.T) {
	g := New(time.Second)
	g.inflight.Store(1)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := g.Wait(ctx); err == nil {
		t.Fatal("want timeout")
	}
}

func TestHoldSessionCount(t *testing.T) {
	g := New(time.Second)
	h := NewHold(g, nil, nil)
	if h.SessionCount() != 0 {
		t.Fatal("idle hold should report 0")
	}
	h.StartSessionDraining()
	if !g.Draining() {
		t.Fatal("should be draining")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if h.SessionCount() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("hold did not finish")
}

func TestDrainingAllowsSessionPushRemote(t *testing.T) {
	g := New(time.Second)
	b := &pitaya.Builder{HandlerHooks: pipeline.NewHandlerHooks(), RemoteHooks: pipeline.NewRemoteHooks()}
	Attach(b, g)
	g.Begin()

	pushCtx := pcontext.AddToPropagateCtx(context.Background(), constants.RouteKey, constants.SessionPushRoute)
	ctx, _, err := b.RemoteHooks.BeforeHandler.ExecuteBeforePipeline(pushCtx, nil)
	if err != nil {
		t.Fatalf("sys.pushsession should pass while draining: %v", err)
	}
	if g.Inflight() != 1 {
		t.Fatalf("allowed push should be tracked, inflight=%d", g.Inflight())
	}
	if _, err := b.RemoteHooks.AfterHandler.ExecuteAfterPipeline(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if g.Inflight() != 0 {
		t.Fatalf("after push inflight=%d", g.Inflight())
	}

	otherCtx := pcontext.AddToPropagateCtx(context.Background(), constants.RouteKey, constants.SessionBindRoute)
	if _, _, err := b.RemoteHooks.BeforeHandler.ExecuteBeforePipeline(otherCtx, nil); err == nil {
		t.Fatal("other remotes should still be rejected while draining")
	}
	if _, _, err := b.HandlerHooks.BeforeHandler.ExecuteBeforePipeline(pushCtx, nil); err == nil {
		t.Fatal("handler hooks should still reject while draining")
	}
}

func TestDrainingAllowsClearInstBindRemote(t *testing.T) {
	g := New(time.Second)
	b := &pitaya.Builder{HandlerHooks: pipeline.NewHandlerHooks(), RemoteHooks: pipeline.NewRemoteHooks()}
	Attach(b, g)
	g.Begin()

	// Pitaya 的 RPCTo 在线上只带两段路由。
	for _, route := range []string{"session.clearinstbind", "connector.session.clearinstbind"} {
		routeCtx := pcontext.AddToPropagateCtx(context.Background(), constants.RouteKey, route)
		ctx, _, err := b.RemoteHooks.BeforeHandler.ExecuteBeforePipeline(routeCtx, nil)
		if err != nil {
			t.Fatalf("%s should pass while draining: %v", route, err)
		}
		if g.Inflight() != 1 {
			t.Fatalf("allowed %s should be tracked, inflight=%d", route, g.Inflight())
		}
		if _, err := b.RemoteHooks.AfterHandler.ExecuteAfterPipeline(ctx, nil, nil); err != nil {
			t.Fatal(err)
		}
		if g.Inflight() != 0 {
			t.Fatalf("after %s inflight=%d", route, g.Inflight())
		}
		if _, _, err := b.HandlerHooks.BeforeHandler.ExecuteBeforePipeline(routeCtx, nil); err == nil {
			t.Fatalf("handler hooks should still reject %s while draining", route)
		}
	}
	other := pcontext.AddToPropagateCtx(context.Background(), constants.RouteKey, "bind.check")
	if _, _, err := b.RemoteHooks.BeforeHandler.ExecuteBeforePipeline(other, nil); err == nil {
		t.Fatal("other remotes should still be rejected while draining")
	}
}
