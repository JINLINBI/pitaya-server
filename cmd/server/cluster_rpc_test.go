package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/JINLINBI/pitaya-server/internal/bootstrap"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/modules"
	"github.com/JINLINBI/pitaya-server/internal/services/connector"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/golang/protobuf/proto"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/component"
	"github.com/topfreegames/pitaya/v3/pkg/config"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/groups"
	"github.com/topfreegames/pitaya/v3/pkg/interfaces"
	"github.com/topfreegames/pitaya/v3/pkg/networkentity"
	"github.com/topfreegames/pitaya/v3/pkg/route"
	"github.com/topfreegames/pitaya/v3/pkg/session"
	"github.com/topfreegames/pitaya/v3/pkg/util"
)

// rpcCluster 在进程内按 Pitaya 的 remote 注册与 protobuf 编解码转发内部 RPC。
type rpcCluster struct {
	t     *testing.T
	nodes map[string]*rpcNode
	calls []string
}

type rpcNode struct {
	pitaya.Pitaya
	gs       *groups.MemoryGroupService
	c        *rpcCluster
	id, typ  string
	handlers []component.Component
	remotes  map[string]*component.Remote
}

func newRPCCluster(t *testing.T) *rpcCluster {
	return &rpcCluster{t: t, nodes: map[string]*rpcNode{}}
}

func (c *rpcCluster) node(id, typ string) *rpcNode {
	n := &rpcNode{
		gs:      groups.NewMemoryGroupService(config.MemoryGroupConfig{TickDuration: time.Minute}),
		c:       c,
		id:      id,
		typ:     typ,
		remotes: map[string]*component.Remote{},
	}
	c.nodes[id] = n
	return n
}

func (n *rpcNode) GetServerID() string { return n.id }

func (n *rpcNode) GetSessionFromCtx(ctx context.Context) session.Session {
	s, _ := ctx.Value(constants.SessionCtxKey).(session.Session)
	return s
}

func (n *rpcNode) Register(c component.Component, _ ...component.Option) {
	n.handlers = append(n.handlers, c)
}

func (n *rpcNode) RegisterRemote(c component.Component, opts ...component.Option) {
	svc := component.NewService(c, opts)
	if err := svc.ExtractRemote(); err != nil {
		n.c.t.Fatalf("extract remote: %v", err)
	}
	for name, r := range svc.Remotes {
		n.remotes[svc.Name+"."+name] = r
	}
}

func (n *rpcNode) RegisterModuleAfter(interfaces.Module, string) error { return nil }

func (n *rpcNode) GetServersByType(typ string) (map[string]*cluster.Server, error) {
	out := map[string]*cluster.Server{}
	for id, peer := range n.c.nodes {
		if peer.typ == typ {
			out[id] = &cluster.Server{ID: id, Type: typ}
		}
	}
	return out, nil
}

func (n *rpcNode) RPC(ctx context.Context, rt string, reply, arg proto.Message) error {
	r, err := route.Decode(rt)
	if err != nil {
		return err
	}
	for id, peer := range n.c.nodes {
		if peer.typ == r.SvType {
			return n.RPCTo(ctx, id, rt, reply, arg)
		}
	}
	return fmt.Errorf("no %s server", r.SvType)
}

func (n *rpcNode) RPCTo(ctx context.Context, serverID, rt string, reply, arg proto.Message) error {
	r, err := route.Decode(rt)
	if err != nil {
		return err
	}
	peer := n.c.nodes[serverID]
	if peer == nil || peer.typ != r.SvType {
		return fmt.Errorf("server %s cannot serve %s", serverID, rt)
	}
	remote := peer.remotes[r.Short()]
	if remote == nil {
		return fmt.Errorf("route not found: %s", rt)
	}
	n.c.calls = append(n.c.calls, serverID+" "+rt)

	data, err := proto.Marshal(arg)
	if err != nil {
		return err
	}
	in := reflect.New(remote.Type.Elem()).Interface().(proto.Message)
	if err := proto.Unmarshal(data, in); err != nil {
		return err
	}
	ret, err := util.Pcall(remote.Method, []reflect.Value{remote.Receiver, reflect.ValueOf(ctx), reflect.ValueOf(in)})
	if err != nil {
		return err
	}
	out, err := proto.Marshal(ret.(proto.Message))
	if err != nil {
		return err
	}
	return proto.Unmarshal(out, reply)
}

func (n *rpcNode) GroupCreate(ctx context.Context, g string) error {
	if err := n.gs.GroupCreate(ctx, g); err != nil {
		return err
	}
	n.c.t.Cleanup(func() { _ = n.gs.GroupDelete(context.Background(), g) })
	return nil
}
func (n *rpcNode) GroupDelete(ctx context.Context, g string) error {
	return n.gs.GroupDelete(ctx, g)
}
func (n *rpcNode) GroupAddMember(ctx context.Context, g, uid string) error {
	return n.gs.GroupAddMember(ctx, g, uid)
}
func (n *rpcNode) GroupRemoveMember(ctx context.Context, g, uid string) error {
	return n.gs.GroupRemoveMember(ctx, g, uid)
}
func (n *rpcNode) GroupMembers(ctx context.Context, g string) ([]string, error) {
	return n.gs.GroupMembers(ctx, g)
}
func (n *rpcNode) GroupContainsMember(ctx context.Context, g, uid string) (bool, error) {
	return n.gs.GroupContainsMember(ctx, g, uid)
}
func (n *rpcNode) GroupCountMembers(ctx context.Context, g string) (int, error) {
	return n.gs.GroupCountMembers(ctx, g)
}
func (n *rpcNode) GroupBroadcast(context.Context, string, string, string, interface{}) error {
	return nil
}
func (n *rpcNode) SendPushToUsers(string, interface{}, []string, string) ([]string, error) {
	return nil, nil
}

type rpcEntity struct {
	networkentity.NetworkEntity
	kicks int
}

func (e *rpcEntity) Push(string, interface{}) error { return nil }
func (e *rpcEntity) Kick(context.Context) error     { e.kicks++; return nil }
func (e *rpcEntity) Close() error                   { return nil }

func rpcFrontend(pool session.SessionPool) (context.Context, session.Session, *rpcEntity) {
	e := &rpcEntity{}
	s := pool.NewSession(e, true)
	return context.WithValue(context.Background(), constants.SessionCtxKey, s), s, e
}

// backendSession 模拟 room backend 上的会话快照，PushToFront 把数据写回 connector 会话。
type backendSession struct {
	session.Session
	front session.Session
}

func (b backendSession) PushToFront(context.Context) error {
	return b.front.SetDataEncoded(b.GetDataEncoded())
}

func rpcBackend(front session.Session) context.Context {
	s := session.NewSessionPool().NewSession(&rpcEntity{}, false, front.UID())
	_ = s.SetDataEncoded(front.GetDataEncoded())
	return context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(backendSession{s, front}))
}

func clusterPlatforms(t *testing.T) (account, noDB *bootstrap.Platform) {
	t.Helper()
	account = initTestPlatform(t, modules.AllOn())
	noDB = &bootstrap.Platform{Settings: account.Settings, Cfg: account.Cfg, JWT: account.JWT, Modules: account.Modules}
	t.Cleanup(func() {
		sessionx.SetAccountGate(nil)
		sessionx.SetDemoLogin(false)
	})
	return account, noDB
}

func registerPlayer(t *testing.T, p *bootstrap.Platform, name string) *domain.LoginResult {
	t.Helper()
	ctx := context.Background()
	if _, err := p.Accounts.Register(ctx, name, "secret1"); err != nil {
		t.Fatal(err)
	}
	login, err := p.Accounts.Login(ctx, name, "secret1")
	if err != nil {
		t.Fatal(err)
	}
	return login
}

func TestClusterCheckBindThroughRegisteredRemote(t *testing.T) {
	acct, noDB := clusterPlatforms(t)
	c := newRPCCluster(t)
	accountNode := c.node("account-5", "account")
	registerAccountRemote(accountNode, acct)
	front := c.node("connector-1", "connector")
	pool := session.NewSessionPool()
	attachAccountGate(front, noDB, "connector")
	registerFrontend(front, noDB, pool, true)
	conn := front.handlers[0].(*connector.Connector)

	alice := registerPlayer(t, acct, "alice")
	ctx, s, e := rpcFrontend(pool)
	resp, err := conn.Bind(ctx, &connector.BindReq{Token: alice.Token})
	if err != nil || resp.Code != 200 || s.UID() != alice.PlayerID {
		t.Fatalf("cluster bind: %+v err=%v", resp, err)
	}
	if want := "account-5 account.account.checkbind"; len(c.calls) != 1 || c.calls[0] != want {
		t.Fatalf("calls=%v want [%s]", c.calls, want)
	}
	if uid, err := sessionx.RequireUID(ctx); err != nil || uid != alice.PlayerID {
		t.Fatalf("cluster recheck: uid=%q err=%v", uid, err)
	}

	ghost, _, err := acct.JWT.Issue("999999", "ghost")
	if err != nil {
		t.Fatal(err)
	}
	other, otherSess, _ := rpcFrontend(pool)
	if resp, err := conn.Bind(other, &connector.BindReq{Token: ghost}); err != nil || resp.Code != 401 || otherSess.UID() != "" {
		t.Fatalf("missing account bind: %+v err=%v", resp, err)
	}

	if err := acct.DB.Model(&domain.Entity{}).Where("id = ?", alice.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if resp, err := conn.Bind(other, &connector.BindReq{Token: alice.Token}); err != nil || resp.Code != 403 || otherSess.UID() != "" {
		t.Fatalf("disabled account bind: %+v err=%v", resp, err)
	}
	if _, err := sessionx.RequireUID(ctx); !errors.Is(err, domain.ErrAccountDisabled) || e.kicks != 1 {
		t.Fatalf("disabled recheck: err=%v kicks=%d", err, e.kicks)
	}

	// 账户库不可用时 CheckBind 返回错误，connector 以 503 拒绝。
	if err := acct.DB.Migrator().DropTable(&domain.Entity{}); err != nil {
		t.Fatal(err)
	}
	if resp, err := conn.Bind(other, &connector.BindReq{Token: alice.Token}); err != nil || resp.Code != 503 || otherSess.UID() != "" {
		t.Fatalf("lookup failure bind: %+v err=%v", resp, err)
	}
}

func TestClusterKickClearsBindThroughRegisteredRemote(t *testing.T) {
	acct, noDB := clusterPlatforms(t)
	c := newRPCCluster(t)
	registerAccountRemote(c.node("account-5", "account"), acct)

	pools := map[string]session.SessionPool{}
	conns := map[string]*connector.Connector{}
	for _, id := range []string{"connector-1", "connector-2"} {
		n := c.node(id, "connector")
		pools[id] = session.NewSessionPool()
		registerFrontend(n, noDB, pools[id], true)
		conns[id] = n.handlers[0].(*connector.Connector)
	}
	bind := func(id, name string) session.Session {
		login := registerPlayer(t, acct, name)
		ctx, s, _ := rpcFrontend(pools[id])
		if resp, err := conns[id].Bind(ctx, &connector.BindReq{Token: login.Token}); err != nil || resp.Code != 200 {
			t.Fatalf("bind %s: %+v err=%v", name, resp, err)
		}
		return s
	}
	owner := bind("connector-1", "alice")
	target := bind("connector-2", "bob")

	roomNode := c.node("room-10", "room")
	attachAccountGate(roomNode, noDB, "room")
	r := registerRoom(roomNode, "connector", noDB, room.NewMemoryLocator(), session.NewSessionPool())
	r.SetFrontendSessions(session.NewSessionPool())

	created, err := r.Create(rpcBackend(owner), &room.CreateReq{})
	if err != nil || created.Code != 200 {
		t.Fatalf("create: %+v err=%v", created, err)
	}
	if ent, err := r.Enter(rpcBackend(target), &room.EnterReq{RoomID: created.RoomID}); err != nil || ent.Code != 200 {
		t.Fatalf("enter: %+v err=%v", ent, err)
	}
	if got := target.Get(room.SessionInstRoomID); got != created.RoomID {
		t.Fatalf("target connector bind=%v want %s", got, created.RoomID)
	}

	c.calls = nil
	kicked, err := r.Kick(rpcBackend(owner), &room.KickReq{RoomID: created.RoomID, UID: target.UID()})
	if err != nil || kicked.Code != 200 {
		t.Fatalf("kick: %+v err=%v", kicked, err)
	}
	if got := target.Get(room.SessionInstRoomID); got != "" {
		t.Fatalf("target connector bind=%v want cleared", got)
	}
	if got := target.Get(room.SessionInstServerID); got != "" {
		t.Fatalf("target connector server=%v want cleared", got)
	}
	if got := owner.Get(room.SessionInstRoomID); got != created.RoomID {
		t.Fatalf("owner bind=%v want %s", got, created.RoomID)
	}
	calls := strings.Join(c.calls, "\n")
	for _, want := range []string{
		"account-5 account.account.checkbind",
		"connector-1 connector.session.clearinstbind",
		"connector-2 connector.session.clearinstbind",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing rpc %q in:\n%s", want, calls)
		}
	}
}

func TestClearInstBindRemoteOnlyOnClusterFrontend(t *testing.T) {
	_, noDB := clusterPlatforms(t)
	c := newRPCCluster(t)
	mono := c.node("mono", "connector")
	registerFrontend(mono, noDB, session.NewSessionPool(), false)
	if len(mono.remotes) != 0 {
		t.Fatalf("monolith should not register cluster remotes: %v", mono.remotes)
	}

	t.Setenv("PITAYA_MODULE_ROOM", "0")
	t.Setenv("PITAYA_MODULE_ROOMINVITE", "0")
	t.Setenv("PITAYA_MODULE_PARTY", "0")
	mods, err := modules.Load(t.TempDir() + "/missing.yaml")
	if err != nil {
		t.Fatal(err)
	}
	off := c.node("off", "connector")
	registerFrontend(off, &bootstrap.Platform{Modules: mods}, session.NewSessionPool(), true)
	if len(off.remotes) != 0 {
		t.Fatalf("room off should not register clearinstbind: %v", off.remotes)
	}
}
