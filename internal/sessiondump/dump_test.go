package sessiondump

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/topfreegames/pitaya/v3/pkg/protos"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type stubEntity struct{}

func (stubEntity) Push(string, interface{}) error { return nil }
func (stubEntity) ResponseMID(context.Context, uint, interface{}, ...bool) error {
	return nil
}
func (stubEntity) Close() error               { return nil }
func (stubEntity) Kick(context.Context) error { return nil }
func (stubEntity) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 3250}
}
func (stubEntity) SendRequest(context.Context, string, string, interface{}) (*protos.Response, error) {
	return nil, nil
}

func TestFromPoolRedactsSecrets(t *testing.T) {
	pool := session.NewSessionPool()
	s := pool.NewSession(stubEntity{}, true)
	if err := s.Set("username", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("jwt_token", "super-secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("password", "pw"); err != nil {
		t.Fatal(err)
	}

	dump := FromPool(pool)
	if dump.Count != 1 || len(dump.Sessions) != 1 {
		t.Fatalf("dump: %+v", dump)
	}
	got := dump.Sessions[0]
	if got.Data["username"] != "alice" {
		t.Fatalf("username: %v", got.Data)
	}
	if got.Data["jwt_token"] != "[redacted]" || got.Data["password"] != "[redacted]" {
		t.Fatalf("secrets leaked: %v", got.Data)
	}
	if got.RemoteAddr == "" {
		t.Fatal("missing remote addr")
	}
}

func TestFromPoolListsByPublicSessionID(t *testing.T) {
	pool := session.NewSessionPool()
	first := pool.NewSession(stubEntity{}, true, "p1")
	second := pool.NewSession(stubEntity{}, true, "p2")
	first.Close()

	dump := FromPool(pool)
	if dump.Count != 1 || len(dump.Sessions) != 1 {
		t.Fatalf("dump after close: %+v", dump)
	}
	if dump.Sessions[0].UID != "p2" || dump.Sessions[0].ID != second.ID() {
		t.Fatalf("want remaining session p2, got %+v", dump.Sessions[0])
	}
}

func TestRedactMapNested(t *testing.T) {
	got := redactMap(map[string]interface{}{
		"username": "bob",
		"auth": map[string]interface{}{
			"access_token": "abc",
			"role":         "player",
		},
	})
	if got["username"] != "bob" {
		t.Fatalf("username: %v", got)
	}
	nested, _ := got["auth"].(map[string]any)
	if nested["access_token"] != "[redacted]" || nested["role"] != "player" {
		t.Fatalf("nested: %v", nested)
	}
}

func TestRedactStringMap(t *testing.T) {
	got := redactValue(map[string]string{"password": "pw", "name": "n"})
	row, _ := got.(map[string]any)
	if row["password"] != "[redacted]" || row["name"] != "n" {
		t.Fatalf("string map: %v", row)
	}
}

func TestRedactSliceOfMaps(t *testing.T) {
	got := redactValue([]interface{}{
		map[string]interface{}{"password": "pw", "name": "n"},
	})
	arr, _ := got.([]any)
	if len(arr) != 1 {
		t.Fatalf("slice: %v", got)
	}
	row, _ := arr[0].(map[string]any)
	if row["password"] != "[redacted]" || row["name"] != "n" {
		t.Fatalf("slice row: %v", row)
	}
}

func TestRedactRenamedJWTValue(t *testing.T) {
	tok := mustJWT(t)
	got := redactMap(map[string]interface{}{
		"username": "alice",
		"cred":     tok,
		"note":     "player",
	})
	if got["username"] != "alice" || got["note"] != "player" {
		t.Fatalf("plain fields: %v", got)
	}
	if got["cred"] != "[redacted]" {
		t.Fatalf("renamed jwt leaked: %v", got)
	}
}

func TestRedactNestedJSONStringAndInnocentKeys(t *testing.T) {
	tok := mustJWT(t)
	payload, err := json.Marshal(map[string]any{
		"cred": tok,
		"role": "player",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := redactMap(map[string]interface{}{
		"username": "bob",
		"blob":     string(payload),
		"meta": map[string]interface{}{
			"hdr": "Bearer " + tok,
			"ok":  true,
		},
		"items": []interface{}{tok, "keep"},
	})
	if got["username"] != "bob" {
		t.Fatalf("username: %v", got)
	}
	blob, _ := got["blob"].(map[string]any)
	if blob["cred"] != "[redacted]" || blob["role"] != "player" {
		t.Fatalf("nested json: %v", got["blob"])
	}
	meta, _ := got["meta"].(map[string]any)
	if meta["hdr"] != "[redacted]" || meta["ok"] != true {
		t.Fatalf("nested bearer: %v", meta)
	}
	items, _ := got["items"].([]any)
	if len(items) != 2 || items[0] != "[redacted]" || items[1] != "keep" {
		t.Fatalf("slice jwt: %v", items)
	}
}

func TestFromPoolRedactsRenamedAndNestedSecrets(t *testing.T) {
	pool := session.NewSessionPool()
	s := pool.NewSession(stubEntity{}, true)
	tok := mustJWT(t)
	if err := s.Set("username", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("cred", tok); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("wrap", map[string]interface{}{"inner": tok}); err != nil {
		t.Fatal(err)
	}

	dump := FromPool(pool)
	if dump.Count != 1 || len(dump.Sessions) != 1 {
		t.Fatalf("dump: %+v", dump)
	}
	got := dump.Sessions[0]
	raw, err := json.Marshal(got.Data)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if strings.Contains(body, tok) {
		t.Fatalf("jwt leaked in dump: %s", body)
	}
	if got.Data["username"] != "alice" {
		t.Fatalf("username: %v", got.Data)
	}
	if got.Data["cred"] != "[redacted]" {
		t.Fatalf("cred: %v", got.Data)
	}
	wrap, _ := got.Data["wrap"].(map[string]any)
	if wrap["inner"] != "[redacted]" {
		t.Fatalf("nested: %v", wrap)
	}
}

func mustJWT(t *testing.T) string {
	t.Helper()
	tok, _, err := auth.NewJWT("test-secret-16ch", 0).Issue("player-1", "alice")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
