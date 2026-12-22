package health

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"github.com/JINLINBI/pitaya-server/internal/platform/env"
	"github.com/JINLINBI/pitaya-server/internal/servertypes"
)

func TestHealthzLivenessIndependentOfReadyChecks(t *testing.T) {
	s := New()
	s.SetChecks([]Check{{
		Name: "etcd",
		Fn:   func(context.Context) error { return errors.New("etcd down") },
	}})
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("before ready: want 503, got %d", rec.Code)
	}

	s.SetReady(true)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz should stay live when deps fail, got %d %s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Fatalf("healthz body: %q", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz should fail when check fails, got %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "not_ready" {
		t.Fatalf("readyz body: %v", body)
	}
}

func TestReadyzOKWhenChecksPass(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetChecks([]Check{{
		Name: "db",
		Fn:   func(context.Context) error { return nil },
	}})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestReadyzNotReadyBeforeStart(t *testing.T) {
	s := New()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d", rec.Code)
	}
}

func TestPprofRequiresAdminToken(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetAdmin(AdminHooks{AdminToken: "secret-token"})
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401 without token, got %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil)
	req.Header.Set("X-Admin-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200 with token, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestPprofHiddenWithoutAdminToken(t *testing.T) {
	s := New()
	s.SetReady(true)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil))
	if rec.Code != http.StatusOK {
		// "/" 兜底仍是 liveness，不应暴露 pprof 索引页。
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Types of profiles") {
			t.Fatalf("pprof should not be mounted, code=%d body=%q", rec.Code, rec.Body.String())
		}
	}
	if strings.Contains(rec.Body.String(), "Types of profiles available") {
		t.Fatal("pprof index leaked without ADMIN_TOKEN")
	}
}

func TestPingDBMemory(t *testing.T) {
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := PingDB(context.Background(), gdb); err != nil {
		t.Fatalf("ping memory db: %v", err)
	}
	if err := PingDB(context.Background(), nil); err == nil {
		t.Fatal("nil db should fail")
	}
}

func TestPingEtcdAndNATSUnreachable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	if err := PingEtcd(ctx, []string{"127.0.0.1:1"}); err == nil {
		t.Fatal("etcd should fail on closed port")
	}
	if err := PingNATS(ctx, "nats://127.0.0.1:1"); err == nil {
		t.Fatal("nats should fail on closed port")
	}
	if err := PingEtcd(context.Background(), nil); err == nil {
		t.Fatal("empty etcd endpoints should fail")
	}
	if err := PingNATS(context.Background(), ""); err == nil {
		t.Fatal("empty nats url should fail")
	}
}

func TestChecksForRoles(t *testing.T) {
	if got := ChecksFor(false, false, nil); len(got) != 0 {
		t.Fatalf("monolith without db flag: %d", len(got))
	}
	cluster := ChecksFor(true, false, nil)
	if len(cluster) != 2 || cluster[0].Name != "etcd" || cluster[1].Name != "nats" {
		t.Fatalf("cluster checks: %+v", names(cluster))
	}
	withDB := ChecksFor(true, true, nil)
	if len(withDB) != 3 || withDB[2].Name != "db" {
		t.Fatalf("account checks: %+v", names(withDB))
	}
	if !env.NeedDB("account") || env.NeedDB("room") || env.NeedDB("connector") {
		t.Fatal("builtin NeedDB flags")
	}
	accountReady := ChecksFor(true, env.NeedDB("account"), nil)
	if len(accountReady) != 3 || accountReady[2].Name != "db" {
		t.Fatalf("account NeedDB should ping db: %+v", names(accountReady))
	}
	for _, b := range servertypes.ExtraBackends() {
		checks := ChecksFor(true, env.NeedDB(b.Name), nil)
		hasDB := false
		for _, c := range checks {
			if c.Name == "db" {
				hasDB = true
			}
		}
		if b.NeedDB && !hasDB {
			t.Fatalf("extra backend %q NeedDB but /readyz checks=%v", b.Name, names(checks))
		}
		if !b.NeedDB && hasDB {
			t.Fatalf("extra backend %q should not ping db: %v", b.Name, names(checks))
		}
	}
}

func names(checks []Check) []string {
	out := make([]string, len(checks))
	for i, c := range checks {
		out[i] = c.Name
	}
	return out
}

func TestAdminCfgReadAndReloadAuth(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetAdmin(AdminHooks{
		AdminToken: "secret-token",
		OnCfgReload: func() (string, map[string]int32, error) {
			return "hash-reload", map[string]int32{"max_friends": 7}, nil
		},
		OnCfgRead: func() (string, map[string]int32, error) {
			return "hash-now", map[string]int32{"max_friends": 50, "item_count": 2}, nil
		},
	})
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/cfg", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("cfg read without token: %d", rec.Code)
	}
	reqWrong := httptest.NewRequest(http.MethodGet, "/admin/cfg", nil)
	reqWrong.Header.Set("X-Admin-Token", "wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqWrong)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("cfg read wrong token: %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/cfg", nil)
	req.Header.Set("X-Admin-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cfg read: %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["hash"] != "hash-now" {
		t.Fatalf("cfg read body: %v", body)
	}

	req = httptest.NewRequest(http.MethodPost, "/admin/cfg/reload", nil)
	req.Header.Set("X-Admin-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reload: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "reloaded" || body["hash"] != "hash-reload" {
		t.Fatalf("reload body: %v", body)
	}

	req = httptest.NewRequest(http.MethodGet, "/admin/cfg/reload", nil)
	req.Header.Set("X-Admin-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("reload GET should stay 405, got %d", rec.Code)
	}
}

func TestAdminSessionDumpAuthAndRedactedPayload(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetAdmin(AdminHooks{AdminToken: "secret-token"})
	s.SetSessionDump(func() (any, error) {
		return map[string]any{
			"count": 1,
			"sessions": []map[string]any{{
				"id":   1,
				"uid":  "p1",
				"data": map[string]any{"username": "alice", "jwt_token": "[redacted]"},
			}},
		}, nil
	})
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/sessions", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("dump without token: %d", rec.Code)
	}
	reqWrong := httptest.NewRequest(http.MethodGet, "/admin/sessions", nil)
	reqWrong.Header.Set("X-Admin-Token", "wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqWrong)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("dump wrong token: %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/sessions", nil)
	req.Header.Set("X-Admin-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dump: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret") {
		t.Fatal("session dump leaked secret")
	}
	if !strings.Contains(rec.Body.String(), "[redacted]") {
		t.Fatalf("dump body: %s", rec.Body.String())
	}
}

func TestAdminRoutesHiddenWithoutToken(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetAdmin(AdminHooks{
		OnCfgRead: func() (string, map[string]int32, error) {
			return "h", nil, nil
		},
	})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/cfg", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Fatalf("admin cfg should fall through to liveness without token, got %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/sessions", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Fatalf("admin sessions should fall through to liveness without token, got %d %q", rec.Code, rec.Body.String())
	}
}

func TestMetricsRequiresAdminToken(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetAdmin(AdminHooks{AdminToken: "secret-token"})
	s.SetMetrics(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "pitaya_bind_total 1\n")
	}))
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("metrics without token: %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("X-Admin-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "pitaya_bind_total") {
		t.Fatalf("metrics: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMetricsHiddenWithoutAdminToken(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetMetrics(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "pitaya_bind_total 1\n")
	}))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Fatalf("metrics should fall through to liveness without token, got %d %q", rec.Code, rec.Body.String())
	}
}

func TestClusterProbesReuseAndClose(t *testing.T) {
	p := OpenClusterProbes([]string{"127.0.0.1:1"}, "nats://127.0.0.1:1")
	checks := p.Checks(false, nil)
	if len(checks) != 2 {
		t.Fatalf("checks=%d", len(checks))
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	if err := p.PingEtcd(ctx); err == nil {
		t.Fatal("etcd should fail on closed port")
	}
	if err := p.PingNATS(ctx); err == nil {
		t.Fatal("nats should fail on closed port")
	}
	if err := p.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := p.PingEtcd(context.Background()); err == nil {
		t.Fatal("closed probes should fail")
	}
}
