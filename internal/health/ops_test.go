package health

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminOpsRequiresToken(t *testing.T) {
	s := New()
	s.SetReady(true)
	s.SetAdmin(AdminHooks{AdminToken: "secret"})
	s.SetOpsReader(func() any {
		return map[string]any{"cfg": map[string]any{"disk_pending": true}}
	})
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/ops", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/ops", nil)
	req.Header.Set("X-Admin-Token", "secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	cfg, _ := body["cfg"].(map[string]any)
	if cfg == nil || cfg["disk_pending"] != true {
		t.Fatalf("body=%v", body)
	}
}