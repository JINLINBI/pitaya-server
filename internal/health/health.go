package health

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const readyTimeout = 5 * time.Second

// Check 就绪探测；失败时 /readyz 返回 503。
type Check struct {
	Name string
	Fn   func(ctx context.Context) error
}

// AdminHooks 可选管理端点（需 ADMIN_TOKEN）。
type AdminHooks struct {
	AdminToken  string
	OnCfgReload func() (hash string, summary map[string]int32, err error)
	OnCfgRead   func() (hash string, summary map[string]int32, err error)
}

// Server 提供 K8s / BTA 健康检查 HTTP。
type Server struct {
	ready       atomic.Bool
	admin       AdminHooks
	checks      []Check
	metrics     http.Handler
	dumpMu      sync.RWMutex
	sessionDump func() (any, error)
	opsMu       sync.RWMutex
	opsReader   func() any
}

// New 创建健康检查服务；初始未就绪。
func New() *Server {
	return &Server{}
}

// SetAdmin 配置管理路由；未设置 token 时不暴露 admin / pprof。
func (s *Server) SetAdmin(h AdminHooks) {
	s.admin = h
}

// SetChecks 配置 /readyz 依赖探测（etcd / NATS / DB）。
func (s *Server) SetChecks(checks []Check) {
	s.checks = append([]Check(nil), checks...)
}

// SetMetrics 在 /metrics 暴露 Prometheus 文本；nil 时不注册。
func (s *Server) SetMetrics(h http.Handler) {
	s.metrics = h
}

// SetReady 标记进程已可对外服务。
func (s *Server) SetReady(v bool) {
	s.ready.Store(v)
}

// SetOpsReader 设置 GET /admin/ops 快照；可在 Listen 之后、SetReady 之前调用。
func (s *Server) SetOpsReader(fn func() any) {
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	s.opsReader = fn
}

// SetSessionDump 设置会话 dump 回调；须在请求到达前配置，可在 Listen 之后调用。
func (s *Server) SetSessionDump(fn func() (any, error)) {
	s.dumpMu.Lock()
	defer s.dumpMu.Unlock()
	s.sessionDump = fn
}

// Handler 构建 HTTP 路由（单测用 httptest）。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleLive)
	mux.HandleFunc("/", s.handleLive)
	mux.HandleFunc("/readyz", s.handleReady)
	token := strings.TrimSpace(s.admin.AdminToken)
	if s.metrics != nil && token != "" {
		mux.Handle("/metrics", s.adminOnly(s.metrics))
	}
	if token != "" && s.admin.OnCfgReload != nil {
		mux.HandleFunc("/admin/cfg/reload", s.handleCfgReload)
	}
	if token != "" && s.admin.OnCfgRead != nil {
		mux.HandleFunc("/admin/cfg", s.handleCfgRead)
	}
	if token != "" {
		mux.HandleFunc("/admin/ops", s.handleOps)
		mux.HandleFunc("/admin/sessions", s.handleSessionDump)
		s.mountPprof(mux, token)
	}
	return mux
}

// ListenAndServe 在 addr 上提供 /healthz、/readyz 与可选管理路由。
func (s *Server) ListenAndServe(addr string) error {
	return http.ListenAndServe(addr, s.Handler())
}

// AddrFromPort 拼健康检查监听地址。
func AddrFromPort(port int) string {
	return fmt.Sprintf(":%d", port)
}

func (s *Server) handleLive(w http.ResponseWriter, _ *http.Request) {
	// 进程存活：启动完成后即 200，不探测 etcd/NATS/DB。BTA / compose 继续用本路径。
	if !s.ready.Load() {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if !s.ready.Load() {
		writeReady(w, http.StatusServiceUnavailable, "not_ready", map[string]string{"process": "not started"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
	defer cancel()

	failed := make(map[string]string)
	for _, c := range s.checks {
		if c.Fn == nil {
			continue
		}
		if err := c.Fn(ctx); err != nil {
			failed[c.Name] = err.Error()
		}
	}
	if len(failed) > 0 {
		writeReady(w, http.StatusServiceUnavailable, "not_ready", failed)
		return
	}
	writeReady(w, http.StatusOK, "ready", nil)
}

func (s *Server) handleCfgReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorizeAdmin(w, r) {
		return
	}
	hash, summary, err := s.admin.OnCfgReload()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "reloaded",
		"hash":    hash,
		"summary": summary,
	})
}

func (s *Server) handleCfgRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorizeAdmin(w, r) {
		return
	}
	hash, summary, err := s.admin.OnCfgRead()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"hash":    hash,
		"summary": summary,
	})
}

func (s *Server) handleOps(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorizeAdmin(w, r) {
		return
	}
	payload := s.opsSnapshot()
	if payload == nil {
		payload = map[string]any{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) opsSnapshot() any {
	s.opsMu.RLock()
	fn := s.opsReader
	s.opsMu.RUnlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func (s *Server) handleSessionDump(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorizeAdmin(w, r) {
		return
	}
	s.dumpMu.RLock()
	fn := s.sessionDump
	s.dumpMu.RUnlock()
	if fn == nil {
		http.Error(w, "sessions unavailable", http.StatusServiceUnavailable)
		return
	}
	payload, err := fn()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.authorizeAdmin(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authorizeAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !s.ready.Load() {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return false
	}
	token := strings.TrimSpace(s.admin.AdminToken)
	if strings.TrimSpace(r.Header.Get("X-Admin-Token")) != token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (s *Server) mountPprof(mux *http.ServeMux, token string) {
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimSpace(r.Header.Get("X-Admin-Token")) != token {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/debug/pprof/", wrap(pprof.Index))
	mux.HandleFunc("/debug/pprof/cmdline", wrap(pprof.Cmdline))
	mux.HandleFunc("/debug/pprof/profile", wrap(pprof.Profile))
	mux.HandleFunc("/debug/pprof/symbol", wrap(pprof.Symbol))
	mux.HandleFunc("/debug/pprof/trace", wrap(pprof.Trace))
}

func writeReady(w http.ResponseWriter, code int, status string, checks map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	body := map[string]any{"status": status}
	if len(checks) > 0 {
		body["checks"] = checks
	}
	_ = json.NewEncoder(w).Encode(body)
}
