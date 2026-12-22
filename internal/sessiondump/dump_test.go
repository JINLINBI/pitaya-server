package sessiondump

import (
	"context"
	"net"
	"testing"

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
