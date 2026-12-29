package obs

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	pcontext "github.com/topfreegames/pitaya/v3/pkg/context"
	"github.com/topfreegames/pitaya/v3/pkg/pipeline"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type startKey struct{}
type requestIDKey struct{}

var (
	registry  = prometheus.NewRegistry()
	bindTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "pitaya_bind_total",
		Help: "connector.bind 调用次数",
	})
	joinTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "pitaya_join_total",
		Help: "room.join 调用次数",
	})
	rpcErrors = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "pitaya_rpc_errors_total",
		Help: "handler / RPC 返回 error 的次数",
	})
	cfgDiskGauge = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "pitaya_cfg_disk_pending",
		Help: "配置远端快照尚未完整落盘时为 1",
	}, func() float64 {
		if cfgDiskPending.Load() {
			return 1
		}
		return 0
	})
	reqLog = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
)

func init() {
	registry.MustRegister(bindTotal, joinTotal, rpcErrors, internalRPCErrors, cfgDiskGauge)
}

// Event 记录运维相关 JSON 日志（与请求日志共用 handler）。
func Event(msg string, attrs ...any) {
	reqLog.Info(msg, attrs...)
}

// SwapEventLogger 临时替换 Event / 请求日志输出（单测用）。
func SwapEventLogger(l *slog.Logger) (restore func()) {
	prev := reqLog
	if l != nil {
		reqLog = l
	}
	return func() { reqLog = prev }
}

// MetricsHandler 返回本进程薄计数的 Prometheus 文本。
func MetricsHandler() http.Handler {
	return promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
}

// Attach 在 builder 上挂请求日志与计数钩子（Build 前调用）。
func Attach(builder *pitaya.Builder, serverID string) {
	if builder == nil {
		return
	}
	before, after := hooks(serverID)
	if builder.HandlerHooks != nil {
		builder.HandlerHooks.BeforeHandler.PushBack(before)
		builder.HandlerHooks.AfterHandler.PushBack(after)
	}
	if builder.RemoteHooks != nil {
		builder.RemoteHooks.BeforeHandler.PushBack(before)
		builder.RemoteHooks.AfterHandler.PushBack(after)
	}
}

func hooks(serverID string) (pipeline.HandlerTempl, pipeline.AfterHandlerTempl) {
	before := func(ctx context.Context, in interface{}) (context.Context, interface{}, error) {
		ctx = context.WithValue(ctx, startKey{}, time.Now())
		ctx = context.WithValue(ctx, requestIDKey{}, requestIDFromCtx(ctx))
		return ctx, in, nil
	}
	after := func(ctx context.Context, out interface{}, err error) (interface{}, error) {
		observe(serverID, ctx, err)
		return out, err
	}
	return before, after
}

func observe(serverID string, ctx context.Context, err error) {
	route := routeFromCtx(ctx)
	uid := uidFromCtx(ctx)
	dur := durationFromCtx(ctx)

	attrs := []any{
		"server_id", serverID,
		"route", route,
		"request_id", requestIDFromCtx(ctx),
		"duration_ms", dur.Milliseconds(),
	}
	if uid != "" {
		attrs = append(attrs, "uid", uid)
	}
	if err != nil {
		attrs = append(attrs, "error", err.Error())
		reqLog.Error("request", attrs...)
		rpcErrors.Inc()
		if isInternalRPCRoute(route) {
			noteInternalRPC(route)
		}
	} else {
		reqLog.Info("request", attrs...)
	}

	switch shortRoute(route) {
	case "connector.bind":
		bindTotal.Inc()
	case "room.join":
		joinTotal.Inc()
	}
}

func requestIDFromCtx(ctx context.Context) string {
	if ctx == nil {
		return uuid.NewString()
	}
	if v, ok := ctx.Value(requestIDKey{}).(string); ok && strings.TrimSpace(v) != "" {
		return v
	}
	if v := pcontext.GetFromPropagateCtx(ctx, constants.RequestIDKey); v != nil {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return uuid.NewString()
}

func routeFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v := pcontext.GetFromPropagateCtx(ctx, constants.RouteKey); v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func uidFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v := ctx.Value(constants.SessionCtxKey)
	if v == nil {
		return ""
	}
	s, ok := v.(session.Session)
	if !ok || s == nil {
		return ""
	}
	return strings.TrimSpace(s.UID())
}

func durationFromCtx(ctx context.Context) time.Duration {
	if ctx == nil {
		return 0
	}
	if t, ok := ctx.Value(startKey{}).(time.Time); ok && !t.IsZero() {
		return time.Since(t)
	}
	if v := pcontext.GetFromPropagateCtx(ctx, constants.StartTimeKey); v != nil {
		if ns, ok := v.(int64); ok && ns > 0 {
			return time.Since(time.Unix(0, ns))
		}
	}
	return 0
}

func shortRoute(route string) string {
	route = strings.TrimSpace(route)
	parts := strings.Split(route, ".")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "." + parts[len(parts)-1]
	}
	return route
}
