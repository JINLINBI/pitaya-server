package room

import (
	"testing"
	"time"

	"github.com/JINLINBI/pitaya-server/internal/platform/ratelimit"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type stubPushSession struct {
	session.Session
	uid    string
	pushes []string
}

func (s *stubPushSession) UID() string { return s.uid }
func (s *stubPushSession) Push(route string, v interface{}) error {
	s.pushes = append(s.pushes, route)
	return nil
}

func TestAllowChatRateLimitPushesError(t *testing.T) {
	r := New(nil, "connector", nil)
	r.SetChatLimiter(ratelimit.New(1, time.Minute))
	s := &stubPushSession{uid: "p1"}
	if !r.allowChat(s, "room.message") {
		t.Fatal("first should pass")
	}
	if r.allowChat(s, "room.message") {
		t.Fatal("second should be limited")
	}
	if len(s.pushes) != 1 || s.pushes[0] != "onError" {
		t.Fatalf("pushes=%v", s.pushes)
	}
}
