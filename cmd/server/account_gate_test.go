package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/bootstrap"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/modules"
	"github.com/JINLINBI/pitaya-server/internal/servertypes"
	"github.com/JINLINBI/pitaya-server/internal/services/connector"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func TestAccountGateFollowsProcessMode(t *testing.T) {
	withDB, noDB := clusterPlatforms(t)
	node := newRPCCluster(t).node("node-1", "connector")

	for _, mode := range []string{"monolith", "standalone", "account"} {
		gate, ok := connDeps(node, withDB, mode).Accounts.(connector.LocalAccounts)
		if !ok || gate.Accounts != withDB.Accounts {
			t.Fatalf("%s: want LocalAccounts, got %T", mode, connDeps(node, withDB, mode).Accounts)
		}
	}

	modes := []string{"connector", "room", "quest"}
	for _, b := range servertypes.ExtraBackends() {
		modes = append(modes, b.Name)
	}
	for _, mode := range modes {
		// 即使平台上带着本进程 Accounts，也不能用它复查玩家。
		for _, p := range []*bootstrap.Platform{withDB, noDB} {
			gate, ok := connDeps(node, p, mode).Accounts.(connector.ClusterAccounts)
			if !ok || gate.App != node {
				t.Fatalf("%s: want ClusterAccounts, got %T", mode, connDeps(node, p, mode).Accounts)
			}
		}
	}
}

func boundSession(t *testing.T, uid string) (context.Context, *rpcEntity) {
	t.Helper()
	ctx, s, e := rpcFrontend(session.NewSessionPool())
	if err := s.Bind(ctx, uid); err != nil {
		t.Fatal(err)
	}
	return ctx, e
}

func TestIndependentBackendRechecksThroughAccount(t *testing.T) {
	acct, _ := clusterPlatforms(t)
	// 独立 backend 自己的库里没有玩家账户。
	backend := initTestPlatform(t, modules.AllOn())

	c := newRPCCluster(t)
	registerAccountRemote(c.node("account-5", "account"), acct)
	node := c.node("quest-20", "quest")
	attachAccountGate(node, backend, "quest")

	alice := registerPlayer(t, acct, "alice")
	ctx, e := boundSession(t, alice.PlayerID)
	if uid, err := sessionx.RequireUID(ctx); err != nil || uid != alice.PlayerID || e.kicks != 0 {
		t.Fatalf("independent recheck: uid=%q err=%v kicks=%d", uid, err, e.kicks)
	}
	if want := "account-5 account.account.checkbind"; len(c.calls) != 1 || c.calls[0] != want {
		t.Fatalf("calls=%v want [%s]", c.calls, want)
	}

	if err := acct.DB.Model(&domain.Entity{}).Where("id = ?", alice.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := sessionx.RequireUID(ctx); !errors.Is(err, domain.ErrAccountDisabled) || e.kicks != 1 {
		t.Fatalf("disabled recheck: err=%v kicks=%d", err, e.kicks)
	}

	delete(c.nodes, "account-5")
	other, oe := boundSession(t, alice.PlayerID)
	if _, err := sessionx.RequireUID(other); !errors.Is(err, domain.ErrAccountLookup) || oe.kicks != 0 {
		t.Fatalf("missing account server: err=%v kicks=%d", err, oe.kicks)
	}
}

func TestMonolithAndAccountRecheckLocally(t *testing.T) {
	p, _ := clusterPlatforms(t)
	alice := registerPlayer(t, p, "alice")
	c := newRPCCluster(t)
	for _, mode := range []string{"monolith", "standalone", "account"} {
		attachAccountGate(c.node(mode+"-1", mode), p, mode)
		ctx, e := boundSession(t, alice.PlayerID)
		if uid, err := sessionx.RequireUID(ctx); err != nil || uid != alice.PlayerID || e.kicks != 0 {
			t.Fatalf("%s local recheck: uid=%q err=%v kicks=%d", mode, uid, err, e.kicks)
		}
	}
	if len(c.calls) != 0 {
		t.Fatalf("local recheck should not rpc: %v", c.calls)
	}
}

func TestFrontendBindUsesProcessMode(t *testing.T) {
	acct, _ := clusterPlatforms(t)
	alice := registerPlayer(t, acct, "alice")
	c := newRPCCluster(t)
	registerAccountRemote(c.node("account-5", "account"), acct)

	for _, tc := range []struct {
		id      string
		cluster bool
		calls   int
	}{
		{id: "mono", cluster: false, calls: 0},
		{id: "connector-1", cluster: true, calls: 1},
	} {
		n := c.node(tc.id, "connector")
		pool := session.NewSessionPool()
		registerFrontend(n, acct, pool, tc.cluster)
		c.calls = nil
		ctx, _, _ := rpcFrontend(pool)
		resp, err := n.handlers[0].(*connector.Connector).Bind(ctx, &connector.BindReq{Token: alice.Token})
		if err != nil || resp.Code != 200 || len(c.calls) != tc.calls {
			t.Fatalf("%s bind: %+v err=%v calls=%v", tc.id, resp, err, c.calls)
		}
	}
}

// 脚手架登记独立 backend 后，用真实 bootstrap 结果验证复查路径。
func TestRegisteredExtraBackendsRecheckThroughAccount(t *testing.T) {
	if len(servertypes.ExtraBackends()) == 0 {
		t.Skip("no scaffolded backend registered")
	}
	acct, _ := clusterPlatforms(t)
	alice := registerPlayer(t, acct, "alice")
	c := newRPCCluster(t)
	registerAccountRemote(c.node("account-5", "account"), acct)

	for _, b := range servertypes.ExtraBackends() {
		t.Setenv("DATABASE_DSN", filepath.Join(t.TempDir(), b.Name+".db"))
		p, err := bootstrap.Init(b.Name, false, modules.AllOn())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		if (p.DB != nil) != b.NeedDB || p.Accounts != nil {
			t.Fatalf("%s: db=%v accounts=%v", b.Name, p.DB != nil, p.Accounts != nil)
		}
		node := c.node(b.Name+"-1", b.Name)
		attachAccountGate(node, p, b.Name)
		registerTypedBackend(node, b.Name, p)
		c.calls = nil
		ctx, e := boundSession(t, alice.PlayerID)
		if _, err := sessionx.RequireUID(ctx); err != nil || e.kicks != 0 || len(c.calls) != 1 {
			t.Fatalf("%s recheck: err=%v kicks=%d calls=%v", b.Name, err, e.kicks, c.calls)
		}
	}
}
