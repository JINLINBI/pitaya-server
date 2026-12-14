package sessionx

import (
	"context"
	"errors"
	"testing"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func TestRequireUID(t *testing.T) {
	t.Parallel()

	pool := session.NewSessionPool()

	t.Run("missing session", func(t *testing.T) {
		t.Parallel()
		uid, err := RequireUID(context.Background())
		if !errors.Is(err, ErrNotBound) {
			t.Fatalf("err = %v, want ErrNotBound", err)
		}
		if uid != "" {
			t.Fatalf("uid = %q, want empty", uid)
		}
	})

	t.Run("unbound session", func(t *testing.T) {
		t.Parallel()
		s := pool.NewSession(nil, false)
		ctx := context.WithValue(context.Background(), constants.SessionCtxKey, s)
		uid, err := RequireUID(ctx)
		if !errors.Is(err, ErrNotBound) {
			t.Fatalf("err = %v, want ErrNotBound", err)
		}
		if uid != "" {
			t.Fatalf("uid = %q, want empty", uid)
		}
	})

	t.Run("bound session", func(t *testing.T) {
		t.Parallel()
		s := pool.NewSession(nil, false, "player-1")
		ctx := context.WithValue(context.Background(), constants.SessionCtxKey, s)
		uid, err := RequireUID(ctx)
		if err != nil {
			t.Fatalf("RequireUID: %v", err)
		}
		if uid != "player-1" {
			t.Fatalf("uid = %q, want player-1", uid)
		}
	})

	t.Run("wrong type in context", func(t *testing.T) {
		t.Parallel()
		ctx := context.WithValue(context.Background(), constants.SessionCtxKey, "not-a-session")
		_, err := RequireUID(ctx)
		if !errors.Is(err, ErrNotBound) {
			t.Fatalf("err = %v, want ErrNotBound", err)
		}
	})
}

func TestRequireSession(t *testing.T) {
	t.Parallel()
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, false, "alice")
	ctx := context.WithValue(context.Background(), constants.SessionCtxKey, s)

	got, err := RequireSession(ctx)
	if err != nil {
		t.Fatalf("RequireSession: %v", err)
	}
	if got.UID() != "alice" {
		t.Fatalf("UID = %q, want alice", got.UID())
	}
}
