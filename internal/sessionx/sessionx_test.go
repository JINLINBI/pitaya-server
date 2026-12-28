package sessionx

import (
	"context"
	"errors"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	"github.com/JINLINBI/pitaya-server/internal/store"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type failGate struct{}

func (failGate) EnsureBindable(context.Context, string) error {
	return errors.New("db down")
}

func resetGate(t *testing.T) {
	t.Helper()
	SetAccountGate(nil)
	t.Cleanup(func() { SetAccountGate(nil) })
}

func boundCtx(uid string) context.Context {
	pool := session.NewSessionPool()
	s := pool.NewSession(&kickEntity{}, false, uid)
	return context.WithValue(context.Background(), constants.SessionCtxKey, s)
}

func TestRequireUID(t *testing.T) {
	resetGate(t)
	SetAccountGate(AllowAllGate{})
	pool := session.NewSessionPool()

	t.Run("missing session", func(t *testing.T) {
		uid, err := RequireUID(context.Background())
		if !errors.Is(err, ErrNotBound) {
			t.Fatalf("err = %v, want ErrNotBound", err)
		}
		if uid != "" {
			t.Fatalf("uid = %q, want empty", uid)
		}
	})

	t.Run("unbound session", func(t *testing.T) {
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
		ctx := context.WithValue(context.Background(), constants.SessionCtxKey, "not-a-session")
		_, err := RequireUID(ctx)
		if !errors.Is(err, ErrNotBound) {
			t.Fatalf("err = %v, want ErrNotBound", err)
		}
	})
}

func TestRequireSession(t *testing.T) {
	resetGate(t)
	SetAccountGate(AllowAllGate{})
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

func accountFixture(t *testing.T) (*domain.Service, *store.Store) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	svc := domain.NewService(st.Accounts, auth.NewJWT("test-secret-16ch", 0), func() *gencfg.Tables { return nil })
	return svc, st
}

func TestRequireUIDEnabledAccountAllowed(t *testing.T) {
	resetGate(t)
	svc, _ := accountFixture(t)
	reg, err := svc.Register(context.Background(), "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	SetAccountGate(LocalAccounts{Accounts: svc})

	uid, err := RequireUID(boundCtx(reg.PlayerID))
	if err != nil {
		t.Fatalf("enabled account: %v", err)
	}
	if uid != reg.PlayerID {
		t.Fatalf("uid = %q, want %q", uid, reg.PlayerID)
	}
}

func TestRequireUIDBoundThenDisabledRejected(t *testing.T) {
	resetGate(t)
	svc, st := accountFixture(t)
	reg, err := svc.Register(context.Background(), "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	SetAccountGate(LocalAccounts{Accounts: svc})
	ctx := boundCtx(reg.PlayerID)
	if _, err := RequireUID(ctx); err != nil {
		t.Fatalf("before disable: %v", err)
	}
	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", reg.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	_, err = RequireUID(ctx)
	if !errors.Is(err, domain.ErrAccountDisabled) {
		t.Fatalf("bound then disabled: err=%v, want ErrAccountDisabled", err)
	}
}

func TestRequireUIDBoundThenMissingRejected(t *testing.T) {
	resetGate(t)
	svc, st := accountFixture(t)
	reg, err := svc.Register(context.Background(), "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}
	SetAccountGate(LocalAccounts{Accounts: svc})
	ctx := boundCtx(reg.PlayerID)
	if _, err := RequireUID(ctx); err != nil {
		t.Fatalf("before delete: %v", err)
	}
	if err := st.DB.Where("id = ?", reg.PlayerID).Delete(&domain.Entity{}).Error; err != nil {
		t.Fatal(err)
	}
	_, err = RequireUID(ctx)
	if !errors.Is(err, domain.ErrAccountNotFound) {
		t.Fatalf("bound then missing: err=%v, want ErrAccountNotFound", err)
	}
}

func TestRequireUIDLookupFailureRejected(t *testing.T) {
	resetGate(t)
	SetAccountGate(failGate{})
	_, err := RequireUID(boundCtx("1"))
	if err == nil {
		t.Fatal("lookup failure must reject")
	}
	code, msg := AuthReject(err)
	if code != 503 || msg != "account lookup failed" {
		t.Fatalf("lookup fail mapping: %d %s", code, msg)
	}
}

func TestRequireUIDNilGateRejected(t *testing.T) {
	resetGate(t)
	_, err := RequireUID(boundCtx("1"))
	if !errors.Is(err, domain.ErrAccountLookup) {
		t.Fatalf("nil gate: err=%v, want ErrAccountLookup", err)
	}
}

func TestClusterAccountsNilAppRejected(t *testing.T) {
	resetGate(t)
	SetAccountGate(ClusterAccounts{})
	_, err := RequireUID(boundCtx("1"))
	if !errors.Is(err, domain.ErrAccountLookup) {
		t.Fatalf("nil cluster app: err=%v, want ErrAccountLookup", err)
	}
}

func TestRequireUIDUnboundSkipsAccountLookup(t *testing.T) {
	resetGate(t)
	SetAccountGate(failGate{})
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, false)
	ctx := context.WithValue(context.Background(), constants.SessionCtxKey, s)
	_, err := RequireUID(ctx)
	if !errors.Is(err, ErrNotBound) {
		t.Fatalf("unbound: err=%v, want ErrNotBound", err)
	}
}
