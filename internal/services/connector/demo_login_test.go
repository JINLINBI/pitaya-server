package connector

import (
	"strconv"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/env"
)

func TestDemoLoginUIDNeverCollidesWithPlayerID(t *testing.T) {
	h := New(nil, Deps{Settings: env.Settings{AllowDemoLogin: true}})
	for _, name := range []string{"1", "007", "alice"} {
		ctx, s := unboundFrontend()
		resp, err := h.Login(ctx, &LoginReq{Username: name})
		if err != nil || resp.Code != 200 {
			t.Fatalf("login %q: %+v err=%v", name, resp, err)
		}
		if resp.UID != "demo:"+name || s.UID() != resp.UID {
			t.Fatalf("login %q: uid=%q session=%q", name, resp.UID, s.UID())
		}
		if _, err := strconv.ParseUint(s.UID(), 10, 64); err == nil {
			t.Fatalf("demo uid %q is numeric", s.UID())
		}
		if got := s.Get("username"); got != name {
			t.Fatalf("username=%v want %q", got, name)
		}
	}
}

func TestDemoLoginDisabledByDefault(t *testing.T) {
	h := New(nil, Deps{})
	ctx, s := unboundFrontend()
	resp, err := h.Login(ctx, &LoginReq{Username: "alice"})
	if err != nil || resp.Code != 403 || s.UID() != "" {
		t.Fatalf("disabled demo login: %+v err=%v uid=%q", resp, err, s.UID())
	}
}
