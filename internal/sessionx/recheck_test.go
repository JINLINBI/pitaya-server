package sessionx

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func TestRecheckerKicksIdleRevokedSessions(t *testing.T) {
	resetGate(t)
	svc, st := accountFixture(t)
	ctx := context.Background()
	ids := map[string]string{}
	for _, name := range []string{"alice", "bob", "carol"} {
		reg, err := svc.Register(ctx, name, "secret1")
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = reg.PlayerID
	}
	SetAccountGate(LocalAccounts{Accounts: svc})
	pool := session.NewSessionPool()
	r := NewRechecker(pool, time.Hour)
	_, alice := frontendSession(t, pool, ids["alice"])
	_, bob := frontendSession(t, pool, ids["bob"])
	_, carol := frontendSession(t, pool, ids["carol"])

	if err := st.DB.Model(&domain.Entity{}).Where("id = ?", ids["alice"]).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB.Where("id = ?", ids["bob"]).Delete(&domain.Entity{}).Error; err != nil {
		t.Fatal(err)
	}
	r.Sweep(ctx)
	if alice.kicks.Load() != 1 || bob.kicks.Load() != 1 || carol.kicks.Load() != 0 {
		t.Fatalf("kicks alice=%d bob=%d carol=%d", alice.kicks.Load(), bob.kicks.Load(), carol.kicks.Load())
	}
}

func TestRecheckerClusterGate(t *testing.T) {
	resetGate(t)
	app := &fakeClusterApp{err: errors.New("nats down")}
	SetAccountGate(ClusterAccounts{App: app})
	pool := session.NewSessionPool()
	r := NewRechecker(pool, time.Hour)
	_, e := frontendSession(t, pool, "7")

	r.Sweep(context.Background())
	if e.kicks.Load() != 0 {
		t.Fatal("transient rpc failure must not kick")
	}
	app.err, app.code = nil, 403
	r.Sweep(context.Background())
	if e.kicks.Load() != 1 {
		t.Fatalf("kicks=%d want 1", e.kicks.Load())
	}
}

func TestRecheckerLoopAndForget(t *testing.T) {
	resetGate(t)
	SetAccountGate(errGate{domain.ErrAccountDisabled})
	pool := session.NewSessionPool()
	r := NewRechecker(pool, 5*time.Millisecond)

	gone := pool.NewSession(&kickEntity{}, true)
	if err := gone.Bind(context.Background(), "2"); err != nil {
		t.Fatal(err)
	}
	for _, cb := range pool.GetSessionCloseCallbacks() {
		cb(gone)
	}
	if len(r.sessions) != 0 {
		t.Fatal("closed session must be forgotten")
	}

	_, e := frontendSession(t, pool, "1")
	r.AfterInit()
	defer r.BeforeShutdown()
	deadline := time.Now().Add(2 * time.Second)
	for e.kicks.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("recheck loop did not kick idle session")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDemoSkipRequiresDemoLogin(t *testing.T) {
	resetGate(t)
	svc, _ := accountFixture(t)
	SetAccountGate(LocalAccounts{Accounts: svc})
	t.Cleanup(func() { SetDemoLogin(false) })

	SetDemoLogin(true)
	ctx, e := frontendSession(t, session.NewSessionPool(), DemoUID("1"))
	if _, err := RequireUID(ctx); err != nil {
		t.Fatalf("demo session with demo login on: %v", err)
	}
	if e.kicks.Load() != 0 {
		t.Fatal("demo session must stay")
	}
	for _, uid := range []string{"alice", DemoUIDPrefix, "999999"} {
		other, _ := frontendSession(t, session.NewSessionPool(), uid)
		if _, err := RequireUID(other); !errors.Is(err, domain.ErrAccountNotFound) {
			t.Fatalf("uid %q: err=%v want ErrAccountNotFound", uid, err)
		}
	}

	SetDemoLogin(false)
	if _, err := RequireUID(ctx); !errors.Is(err, domain.ErrAccountNotFound) {
		t.Fatalf("demo session with demo login off: err=%v", err)
	}
}
