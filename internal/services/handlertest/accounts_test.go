package handlertest

import (
	"errors"
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
)

func TestUseMemoryAccountsReusesTopLevelScope(t *testing.T) {
	UseMemoryAccounts(t, "1")
	UseMemoryAccounts(t, "2")
	if _, err := sessionx.RequireUID(Bound("2")); err != nil {
		t.Fatalf("second call should append uid 2: %v", err)
	}
}

func TestUseMemoryAccountsRechecksBoundSessions(t *testing.T) {
	UseMemoryAccounts(t, "1", "2")
	for _, uid := range []string{"1", "2"} {
		if got, err := sessionx.RequireUID(Bound(uid)); err != nil || got != uid {
			t.Fatalf("seeded uid %s: got=%q err=%v", uid, got, err)
		}
	}
	for _, uid := range []string{"3", "alice"} {
		if _, err := sessionx.RequireUID(Bound(uid)); !errors.Is(err, domain.ErrAccountNotFound) {
			t.Fatalf("unknown uid %s: err=%v want ErrAccountNotFound", uid, err)
		}
	}
}
