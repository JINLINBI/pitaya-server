package sessionx

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/services/account/accountpb"
	"github.com/golang/protobuf/proto"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/agent"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/conn/message"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/networkentity"
	"github.com/topfreegames/pitaya/v3/pkg/protos"
	"github.com/topfreegames/pitaya/v3/pkg/remote"
	"github.com/topfreegames/pitaya/v3/pkg/route"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type kickEntity struct {
	networkentity.NetworkEntity
	kicks  atomic.Int32
	closed atomic.Int32
}

func (e *kickEntity) Kick(context.Context) error { e.kicks.Add(1); return nil }
func (e *kickEntity) Close() error               { e.closed.Add(1); return nil }

func frontendSession(t *testing.T, pool session.SessionPool, uid string) (context.Context, *kickEntity) {
	t.Helper()
	e := &kickEntity{}
	s := pool.NewSession(e, true)
	if err := s.Bind(context.Background(), uid); err != nil {
		t.Fatal(err)
	}
	return context.WithValue(context.Background(), constants.SessionCtxKey, s), e
}

type errGate struct{ err error }

func (g errGate) EnsureBindable(context.Context, string) error { return g.err }

func TestRevokedAccountKicksFrontendSession(t *testing.T) {
	for _, reason := range []error{domain.ErrAccountDisabled, domain.ErrAccountNotFound} {
		t.Run(reason.Error(), func(t *testing.T) {
			resetGate(t)
			SetAccountGate(errGate{reason})
			ctx, e := frontendSession(t, session.NewSessionPool(), "1")
			if _, err := RequireSession(ctx); !errors.Is(err, reason) {
				t.Fatalf("err=%v want %v", err, reason)
			}
			if e.kicks.Load() != 1 || e.closed.Load() != 1 {
				t.Fatalf("session must be kicked and closed: kicks=%d closed=%d", e.kicks.Load(), e.closed.Load())
			}
		})
	}
}

func TestLookupFailureDoesNotKickSession(t *testing.T) {
	resetGate(t)
	for _, g := range []AccountGate{nil, failGate{}, errGate{domain.ErrAccountLookup}, ClusterAccounts{}} {
		SetAccountGate(g)
		ctx, e := frontendSession(t, session.NewSessionPool(), "1")
		if _, err := RequireSession(ctx); err == nil {
			t.Fatal("lookup failure must reject")
		}
		if e.kicks.Load() != 0 {
			t.Fatalf("lookup failure must not kick (%T)", g)
		}
	}
}

func TestNonNumericUIDIsRechecked(t *testing.T) {
	resetGate(t)
	svc, _ := accountFixture(t)
	SetAccountGate(LocalAccounts{Accounts: svc})
	for _, uid := range []string{"alice", "0", "demo:alice"} {
		ctx, e := frontendSession(t, session.NewSessionPool(), uid)
		if _, err := RequireUID(ctx); !errors.Is(err, domain.ErrAccountNotFound) {
			t.Fatalf("uid %q: err=%v want ErrAccountNotFound", uid, err)
		}
		if e.kicks.Load() != 1 {
			t.Fatalf("uid %q: unknown session must be kicked", uid)
		}
	}
}

type fakeClusterApp struct {
	pitaya.Pitaya
	code int32
	err  error
}

func (a *fakeClusterApp) RPC(_ context.Context, rt string, reply, _ proto.Message) error {
	if rt != "account.account.checkbind" {
		return errors.New("unexpected route " + rt)
	}
	if a.err != nil {
		return a.err
	}
	reply.(*accountpb.BindCheckResp).Code = a.code
	return nil
}

type fakeDiscovery struct{ cluster.ServiceDiscovery }

func (fakeDiscovery) GetServer(id string) (*cluster.Server, error) {
	return &cluster.Server{ID: id, Type: "connector"}, nil
}

// fakeFrontendRPC 把 backend 发出的 sys.kick 交给 connector 的真实 sys 处理。
type fakeFrontendRPC struct {
	cluster.RPCClient
	sys *remote.Sys
}

func (f fakeFrontendRPC) Call(ctx context.Context, _ protos.RPCType, rt *route.Route, _ session.Session, msg *message.Message, _ *cluster.Server) (*protos.Response, error) {
	if rt.Short() != constants.KickRoute {
		return nil, errors.New("unexpected route " + rt.Short())
	}
	kick := &protos.KickMsg{}
	if err := proto.Unmarshal(msg.Data, kick); err != nil {
		return nil, err
	}
	if _, err := f.sys.Kick(ctx, kick); err != nil {
		return nil, err
	}
	return &protos.Response{}, nil
}

func TestRevokedAccountKicksClusterSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		app  *fakeClusterApp
		kick int32
	}{
		{"disabled", &fakeClusterApp{code: 403}, 1},
		{"missing", &fakeClusterApp{code: 401}, 1},
		{"rpc failure", &fakeClusterApp{err: errors.New("nats down")}, 0},
		{"unexpected code", &fakeClusterApp{code: 500}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetGate(t)
			SetAccountGate(ClusterAccounts{App: tc.app})
			front := session.NewSessionPool()
			_, e := frontendSession(t, front, "7")
			ra, err := agent.NewRemote(&protos.Session{Id: 1, Uid: "7"}, "", fakeFrontendRPC{sys: remote.NewSys(front)}, nil, nil, fakeDiscovery{}, "connector-1", nil, session.NewSessionPool())
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(context.Background(), constants.SessionCtxKey, ra.Session)
			if _, err := RequireSession(ctx); err == nil {
				t.Fatal("must reject")
			}
			if got := e.kicks.Load(); got != tc.kick {
				t.Fatalf("frontend kicks=%d want %d", got, tc.kick)
			}
		})
	}
}
