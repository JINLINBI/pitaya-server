package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/conn/message"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	pcontext "github.com/topfreegames/pitaya/v3/pkg/context"
	piterr "github.com/topfreegames/pitaya/v3/pkg/errors"
	"github.com/topfreegames/pitaya/v3/pkg/protos"
	"github.com/topfreegames/pitaya/v3/pkg/route"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func TestObserveBindJoinAndRPCError(t *testing.T) {
	bindBefore := testutil.ToFloat64(bindTotal)
	joinBefore := testutil.ToFloat64(joinTotal)
	errBefore := testutil.ToFloat64(rpcErrors)

	var buf bytes.Buffer
	prev := reqLog
	reqLog = slog.New(slog.NewJSONHandler(&buf, nil))
	t.Cleanup(func() { reqLog = prev })

	before, after := hooks("room-10")

	ctx := requestCtx("room.room.join", "player-1")
	ctx, _, err := before(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := after(ctx, "ok", nil); err != nil {
		t.Fatal(err)
	}

	ctx = requestCtx("connector.bind", "player-1")
	ctx, _, _ = before(ctx, nil)
	if _, err := after(ctx, "ok", nil); err != nil {
		t.Fatal(err)
	}

	ctx = requestCtx("account.mailbox.list", "player-1")
	ctx, _, _ = before(ctx, nil)
	if _, err := after(ctx, nil, errors.New("boom")); err == nil || err.Error() != "boom" {
		t.Fatalf("after hook should keep handler error, got %v", err)
	}

	if got := testutil.ToFloat64(joinTotal) - joinBefore; got != 1 {
		t.Fatalf("join counter delta %v", got)
	}
	if got := testutil.ToFloat64(bindTotal) - bindBefore; got != 1 {
		t.Fatalf("bind counter delta %v", got)
	}
	if got := testutil.ToFloat64(rpcErrors) - errBefore; got != 1 {
		t.Fatalf("rpc error counter delta %v", got)
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 log lines, got %d: %s", len(lines), buf.String())
	}
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &last); err != nil {
		t.Fatal(err)
	}
	if last["server_id"] != "room-10" || last["route"] != "account.mailbox.list" || last["uid"] != "player-1" {
		t.Fatalf("log fields: %v", last)
	}
	if last["error"] != "boom" {
		t.Fatalf("want error field, got %v", last)
	}
	if _, ok := last["duration_ms"]; !ok {
		t.Fatalf("missing duration_ms: %v", last)
	}
	if id, _ := last["request_id"].(string); strings.TrimSpace(id) == "" {
		t.Fatalf("missing request_id: %v", last)
	}
}

func TestObserveOmitsUIDWhenUnbound(t *testing.T) {
	var buf bytes.Buffer
	prev := reqLog
	reqLog = slog.New(slog.NewJSONHandler(&buf, nil))
	t.Cleanup(func() { reqLog = prev })

	before, after := hooks("connector-1")
	ctx := requestCtx("account.account.login", "")
	ctx, _, _ = before(ctx, nil)
	_, _ = after(ctx, "ok", nil)

	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatal(err)
	}
	if _, ok := line["uid"]; ok {
		t.Fatalf("unbound request should omit uid: %v", line)
	}
	if id, _ := line["request_id"].(string); strings.TrimSpace(id) == "" {
		t.Fatalf("missing request_id: %v", line)
	}
}

func TestObserveUsesPropagatedRequestID(t *testing.T) {
	var buf bytes.Buffer
	prev := reqLog
	reqLog = slog.New(slog.NewJSONHandler(&buf, nil))
	t.Cleanup(func() { reqLog = prev })

	before, after := hooks("connector-1")
	ctx := requestCtx("room.room.join", "player-1")
	ctx = pcontext.AddToPropagateCtx(ctx, constants.RequestIDKey, "req-abc")
	ctx, _, _ = before(ctx, nil)
	_, _ = after(ctx, "ok", nil)

	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatal(err)
	}
	if line["request_id"] != "req-abc" {
		t.Fatalf("want propagated request_id, got %v", line)
	}
}

func TestRPCTransportErrorIncrementsCounter(t *testing.T) {
	before := testutil.ToFloat64(rpcErrors)
	inner := &stubRPC{err: errors.New("nats: timeout")}
	cli := WrapRPCClient(inner)
	_, err := cli.Call(context.Background(), 0, nil, nil, nil, nil)
	if err == nil {
		t.Fatal("want call error")
	}
	if got := testutil.ToFloat64(rpcErrors) - before; got != 1 {
		t.Fatalf("transport rpc error delta %v", got)
	}

	before = testutil.ToFloat64(rpcErrors)
	inner.err = &piterr.Error{Code: "CN-MAILBOX", Message: "mailbox unavailable"}
	_, err = cli.Call(context.Background(), 0, nil, nil, nil, nil)
	if err == nil {
		t.Fatal("want backend error")
	}
	if got := testutil.ToFloat64(rpcErrors) - before; got != 0 {
		t.Fatalf("backend handler error should not double-count on frontend, delta %v", got)
	}

	before = testutil.ToFloat64(rpcErrors)
	inner.err = &piterr.Error{Code: "PIT-408", Message: "rpc client: request timeout"}
	_, err = cli.Call(context.Background(), 0, nil, nil, nil, nil)
	if err == nil {
		t.Fatal("want timeout")
	}
	if got := testutil.ToFloat64(rpcErrors) - before; got != 1 {
		t.Fatalf("rpc timeout delta %v", got)
	}
}

type stubRPC struct {
	err error
}

func (s *stubRPC) Send(string, []byte) error                            { return nil }
func (s *stubRPC) SendPush(string, *cluster.Server, *protos.Push) error { return nil }
func (s *stubRPC) SendKick(string, string, *protos.KickMsg) error       { return nil }
func (s *stubRPC) BroadcastSessionBind(string) error                    { return nil }
func (s *stubRPC) Init() error                                          { return nil }
func (s *stubRPC) AfterInit()                                           {}
func (s *stubRPC) BeforeShutdown()                                      {}
func (s *stubRPC) Shutdown() error                                      { return nil }
func (s *stubRPC) Call(context.Context, protos.RPCType, *route.Route, session.Session, *message.Message, *cluster.Server) (*protos.Response, error) {
	return nil, s.err
}

func TestMetricsHandlerExposesCounters(t *testing.T) {
	rec := httptest.NewRecorder()
	MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, name := range []string{"pitaya_bind_total", "pitaya_join_total", "pitaya_rpc_errors_total"} {
		if !strings.Contains(body, name) {
			t.Fatalf("metrics missing %s:\n%s", name, body)
		}
	}
}

func TestShortRoute(t *testing.T) {
	cases := map[string]string{
		"connector.bind":    "connector.bind",
		"room.room.join":    "room.join",
		"room.join":         "room.join",
		"account.room.join": "room.join",
		"":                  "",
	}
	for in, want := range cases {
		if got := shortRoute(in); got != want {
			t.Fatalf("%q: want %q got %q", in, want, got)
		}
	}
}

func requestCtx(route, uid string) context.Context {
	ctx := pcontext.AddToPropagateCtx(context.Background(), constants.RouteKey, route)
	return context.WithValue(ctx, constants.SessionCtxKey, &stubSession{uid: uid})
}

// stubSession 只实现日志所需的 UID。
type stubSession struct {
	session.Session
	uid string
}

func (s *stubSession) UID() string { return s.uid }
