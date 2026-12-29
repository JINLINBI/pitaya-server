package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/bootstrap"
	"github.com/JINLINBI/pitaya-server/internal/health"
	"github.com/JINLINBI/pitaya-server/internal/modules"
	"github.com/JINLINBI/pitaya-server/internal/obs"
	"github.com/JINLINBI/pitaya-server/internal/platform/drain"
	"github.com/JINLINBI/pitaya-server/internal/platform/env"
	"github.com/JINLINBI/pitaya-server/internal/platform/pitayalog"
	"github.com/JINLINBI/pitaya-server/internal/servertypes"
	"github.com/JINLINBI/pitaya-server/internal/serverwire"
	"github.com/JINLINBI/pitaya-server/internal/services/account"
	"github.com/JINLINBI/pitaya-server/internal/services/connector"
	// scaffold:service-imports:begin
	"github.com/JINLINBI/pitaya-server/internal/services/friends"
	"github.com/JINLINBI/pitaya-server/internal/services/inventory"
	"github.com/JINLINBI/pitaya-server/internal/services/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/services/party"
	"github.com/JINLINBI/pitaya-server/internal/services/roominvite"
	"github.com/JINLINBI/pitaya-server/internal/services/shop"
	// scaffold:service-imports:end
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessiondump"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/acceptor"
	"github.com/topfreegames/pitaya/v3/pkg/component"
	"github.com/topfreegames/pitaya/v3/pkg/config"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func main() {
	svType := flag.String("type", "connector", "server type: connector | room | account | monolith | <scaffolded backend>")
	port := flag.Int("port", 3250, "TCP acceptor port (frontend only)")
	nodeID := flag.Int("node_id", 0, "node id；未设 PITAYA_SERVER_ID/SERIAL 时推导稳定 server.ID（{type}-{node_id}）")
	healthPort := flag.Int("health_port", 8008, "HTTP health check port")
	configPath := flag.String("config", "", "Pitaya YAML 配置路径（默认 PITAYA_CONFIG 或 configs/pitaya.yaml）")
	flag.Parse()

	mode := strings.ToLower(strings.TrimSpace(*svType))
	if !servertypes.Known(mode) {
		log.Fatalf("unknown --type %q (want %s)", *svType, servertypes.KnownHelp())
	}
	cluster := servertypes.IsCluster(mode)

	pitayalog.Init(!cluster)

	cfgPath := serverwire.ResolvePitayaConfigPath(*configPath)
	mods, err := modules.Load(cfgPath)
	if err != nil {
		log.Fatalf("modules: %v", err)
	}
	if err := modules.ValidateProcess(mode, mods); err != nil {
		log.Fatalf("modules: %v", err)
	}

	platform, err := bootstrap.Init(mode, cluster, mods)
	if err != nil {
		log.Fatalf("bootstrap: %v", err)
	}
	defer platform.Close()
	log.Printf("platform ready (%s) %s", platform.Settings.String(), mods.Summary())

	hs := health.New()
	admin := health.AdminHooks{AdminToken: platform.Settings.AdminToken}
	if platform.Cfg != nil {
		admin.OnCfgReload = func() (hash string, summary map[string]int32, err error) {
			if err := platform.Cfg.Reload(context.Background()); err != nil {
				return "", nil, err
			}
			return platform.Cfg.Hash(), platform.Cfg.Summary(), nil
		}
		admin.OnCfgRead = func() (hash string, summary map[string]int32, err error) {
			return platform.Cfg.Hash(), platform.Cfg.Summary(), nil
		}
	}
	hs.SetAdmin(admin)
	hs.SetMetrics(obs.MetricsHandler())
	if cluster {
		probes := health.OpenClusterProbes(
			splitCSV(os.Getenv("PITAYA_ETCD_ENDPOINTS")),
			strings.TrimSpace(os.Getenv("PITAYA_NATS_URL")),
		)
		defer probes.Close()
		hs.SetChecks(probes.Checks(env.NeedDB(mode), platform.DB))
	} else {
		hs.SetChecks(health.ChecksFor(false, env.NeedDB(mode), platform.DB))
	}
	go func() {
		addr := health.AddrFromPort(*healthPort)
		log.Printf("health listening on %s", addr)
		if err := hs.ListenAndServe(addr); err != nil {
			log.Printf("health server stopped: %v", err)
		}
	}()

	pitayaCfg, err := serverwire.LoadPitayaConfig(cfgPath)
	if err != nil {
		log.Fatalf("pitaya config: %v", err)
	}
	if _, statErr := os.Stat(cfgPath); statErr == nil {
		log.Printf("pitaya config loaded from %s", cfgPath)
	} else {
		log.Printf("pitaya config %s not found, using built-in defaults", cfgPath)
	}
	serverwire.ApplyDrain(pitayaCfg, platform.Settings.DrainTimeout)
	log.Printf("graceful drain enabled timeout=%s (SIGTERM)", platform.Settings.DrainTimeout)

	switch mode {
	case "monolith", "standalone":
		runMonolith(*port, *nodeID, hs, platform, pitayaCfg)
	case "connector":
		runClusterFrontend(*port, *nodeID, hs, platform, pitayaCfg)
	case "room", "account":
		runClusterBackend(mode, *nodeID, hs, platform, pitayaCfg)
	default:
		if servertypes.IsExtraBackend(mode) {
			runClusterBackend(mode, *nodeID, hs, platform, pitayaCfg)
			return
		}
		log.Fatalf("unknown --type %q (want %s)", *svType, servertypes.KnownHelp())
	}
}

// connDeps 按进程类型选择账户复查方式：monolith 与 account 查本进程账户库，
// 其余集群进程（含需库的独立 backend）经 account.account.checkbind 询问 account。
func connDeps(app pitaya.Pitaya, p *bootstrap.Platform, svType string) connector.Deps {
	d := connector.Deps{JWT: p.JWT, Settings: p.Settings}
	if servertypes.HostsAccounts(svType) {
		d.Accounts = connector.LocalAccounts{Accounts: p.Accounts}
	} else {
		d.Accounts = connector.ClusterAccounts{App: app}
	}
	return d
}

func attachAccountGate(app pitaya.Pitaya, p *bootstrap.Platform, svType string) {
	sessionx.SetAccountGate(connDeps(app, p, svType).Accounts)
	sessionx.SetDemoLogin(p.Settings.AllowDemoLogin)
}

func acctDeps(p *bootstrap.Platform) account.Deps {
	return account.Deps{Accounts: p.Accounts, RegisterLimit: p.RegisterLimit, LoginLimit: p.LoginLimit}
}

func newDrainGate(p *bootstrap.Platform) *drain.Gate {
	return drain.New(p.Settings.DrainTimeout)
}

func registerDrain(app pitaya.Pitaya, gate *drain.Gate, acc acceptor.Acceptor, pool session.SessionPool) {
	if err := app.RegisterModule(drain.NewHold(gate, acc, pool), "drain"); err != nil {
		log.Fatalf("drain module: %v", err)
	}
}

// scaffold:deps:begin
func mailboxDeps(p *bootstrap.Platform) mailbox.Deps {
	return mailbox.Deps{Mailbox: p.Mailbox}
}

func friendsDeps(p *bootstrap.Platform) friends.Deps {
	return friends.Deps{Friends: p.Friends}
}

func inventoryDeps(p *bootstrap.Platform) inventory.Deps {
	return inventory.Deps{
		Inventory:        p.Inventory,
		AllowClientGrant: !p.Settings.IsProduction(),
	}
}

func shopDeps(p *bootstrap.Platform) shop.Deps {
	return shop.Deps{Shop: p.Shop}
}

func roomInviteDeps(p *bootstrap.Platform, rooms roominvite.RoomGate, push roominvite.Pusher) roominvite.Deps {
	return roominvite.Deps{
		Invites:      p.RoomInvites,
		Rooms:        rooms,
		Push:         push,
		FrontendType: "connector",
	}
}

func partyDeps(p *bootstrap.Platform, rooms party.RoomGate, push party.Pusher) party.Deps {
	return party.Deps{
		Party:        p.Parties,
		Rooms:        rooms,
		Push:         push,
		FrontendType: "connector",
	}
}

// scaffold:deps:end

func attachSessionDump(hs *health.Server, pool session.SessionPool) {
	if hs == nil {
		return
	}
	hs.SetSessionDump(func() (any, error) {
		return sessiondump.FromPool(pool), nil
	})
}

func attachGroups(builder *pitaya.Builder, cluster bool, cfg *config.PitayaConfig) {
	gs, err := serverwire.NewGroupService(cluster, cfg)
	if err != nil {
		log.Fatalf("groups: %v", err)
	}
	builder.Groups = gs
}

func applyServerIdentity(builder *pitaya.Builder, svType string, nodeID int) string {
	id, err := serverwire.ResolveServerID(svType, nodeID)
	if err != nil {
		log.Fatalf("server id: %v", err)
	}
	if err := serverwire.ApplyServerID(builder, id); err != nil {
		log.Fatalf("server id: %v", err)
	}
	serverwire.AnnotateServerMetadata(builder.Server, nodeID)
	return builder.Server.ID
}

func runMonolith(port, nodeID int, hs *health.Server, platform *bootstrap.Platform, cfg *config.PitayaConfig) {
	builder := pitaya.NewDefaultBuilder(true, "connector", pitaya.Standalone, map[string]string{}, *cfg)
	acc := sessionx.WrapAcceptor(acceptor.NewTCPAcceptor(fmt.Sprintf(":%d", port)))
	builder.AddAcceptor(acc)
	attachGroups(builder, false, cfg)
	sid := applyServerIdentity(builder, "connector", nodeID)
	obs.Attach(builder, sid)
	gate := newDrainGate(platform)
	drain.Attach(builder, gate)

	var app pitaya.Pitaya
	if platform.ModuleOn("room") {
		room.AttachFrontendLeaveHook(builder.SessionPool, &app)
	}
	// scaffold:frontend-leave:begin
	// scaffold:frontend-leave:end
	app = builder.Build()
	defer app.Shutdown()
	registerDrain(app, gate, acc, builder.SessionPool)
	attachSessionDump(hs, builder.SessionPool)
	attachAccountGate(app, platform, "monolith")

	registerFrontend(app, platform, builder.SessionPool, false)
	registerAccount(app, platform)
	// scaffold:account-handlers:begin
	registerMailbox(app, platform)
	registerFriends(app, platform)
	registerInventory(app, platform)
	registerShop(app, platform)
	// scaffold:account-handlers:end
	// scaffold:monolith-extra-handlers:begin
	// scaffold:monolith-extra-handlers:end
	rm := registerRoom(app, "connector", platform, nil, builder.SessionPool)
	registerRoomInvite(app, platform, roominvite.NewLocalGate(rm), app)
	registerParty(app, platform, party.NewLocalGate(rm), app)
	attachOpsReader(hs, platform, opsParts{room: rm})

	hs.SetReady(true)
	log.Printf("monolith listening tcp :%d server_id=%s groups=memory", port, sid)
	app.Start()
}

func runClusterFrontend(port, nodeID int, hs *health.Server, platform *bootstrap.Platform, cfg *config.PitayaConfig) {
	serverwire.ApplyClusterEnv(cfg)

	builder := pitaya.NewDefaultBuilder(true, "connector", pitaya.Cluster, map[string]string{}, *cfg)
	acc := sessionx.WrapAcceptor(acceptor.NewTCPAcceptor(fmt.Sprintf(":%d", port)))
	builder.AddAcceptor(acc)
	attachGroups(builder, true, cfg)
	sid := applyServerIdentity(builder, "connector", nodeID)
	obs.Attach(builder, sid)
	obs.AttachRPC(builder)
	gate := newDrainGate(platform)
	drain.Attach(builder, gate)

	var app pitaya.Pitaya
	// 大厅退组必须在 frontend：backend room.Join 无法注册 session.OnClose。
	if platform.ModuleOn("room") {
		room.AttachFrontendLeaveHook(builder.SessionPool, &app)
	}
	// scaffold:frontend-leave:begin
	// scaffold:frontend-leave:end
	app = builder.Build()
	defer app.Shutdown()
	registerDrain(app, gate, acc, builder.SessionPool)
	attachSessionDump(hs, builder.SessionPool)
	attachAccountGate(app, platform, "connector")

	registerFrontend(app, platform, builder.SessionPool, true)
	// 实例房：有 roomId 或 exit/kick 会话实例房则查 etcd 目录再粘到 owner；payload serverId 不得绕过目录；无 roomId 且无 serverId 的大厅请求取服务发现 map 遍历到的第一个副本。
	if platform.ModuleOn("room") {
		roomLoc, err := room.NewEtcdLocator(splitCSV(os.Getenv("PITAYA_ETCD_ENDPOINTS")))
		if err != nil {
			log.Fatalf("room locator: %v", err)
		}
		defer roomLoc.Close()
		if err := room.AddStickyRoute(app, roomLoc); err != nil {
			log.Fatalf("room sticky route: %v", err)
		}
		attachOpsReader(hs, platform, opsParts{loc: roomLoc})
	} else {
		attachOpsReader(hs, platform, opsParts{})
	}
	// scaffold:frontend-sticky:begin
	// scaffold:frontend-sticky:end

	hs.SetReady(true)
	log.Printf("connector listening tcp :%d server_id=%s groups=etcd etcd=%v nats=%s",
		port, sid, cfg.Cluster.SD.Etcd.Endpoints, cfg.Cluster.RPC.Client.Nats.Connect)
	app.Start()
}

func runClusterBackend(svType string, nodeID int, hs *health.Server, platform *bootstrap.Platform, cfg *config.PitayaConfig) {
	serverwire.ApplyClusterEnv(cfg)

	builder := pitaya.NewDefaultBuilder(false, svType, pitaya.Cluster, map[string]string{}, *cfg)
	attachGroups(builder, true, cfg)
	sid := applyServerIdentity(builder, svType, nodeID)
	obs.Attach(builder, sid)
	obs.AttachRPC(builder)
	gate := newDrainGate(platform)
	drain.Attach(builder, gate)
	app := builder.Build()
	defer app.Shutdown()
	registerDrain(app, gate, nil, builder.SessionPool)
	attachSessionDump(hs, builder.SessionPool)
	attachAccountGate(app, platform, svType)

	switch svType {
	case "account":
		// 仅 Register handler：客户端经 connector 用三元组路由转发（account.account.*）。
		registerAccount(app, platform)
		registerAccountRemote(app, platform)
		// scaffold:account-handlers:begin
		registerMailbox(app, platform)
		registerFriends(app, platform)
		registerInventory(app, platform)
		registerShop(app, platform)
		// scaffold:account-handlers:end
		if platform.ModuleOn("roominvite") || platform.ModuleOn("party") {
			roomLoc, err := room.NewEtcdLocator(splitCSV(os.Getenv("PITAYA_ETCD_ENDPOINTS")))
			if err != nil {
				log.Fatalf("room locator: %v", err)
			}
			defer roomLoc.Close()
			ownerBinds := room.NewClusterOwnerBindChecker(app)
			registerRoomInvite(app, platform, roominvite.WithOwnerBindCheck(roominvite.NewClusterGate(app, roomLoc), ownerBinds), app)
			registerParty(app, platform, party.WithOwnerBindCheck(party.NewClusterGate(app, roomLoc), ownerBinds), app)
		}
		attachOpsReader(hs, platform, opsParts{})
		log.Printf("account backend started server_id=%s etcd=%v nats=%s",
			sid, cfg.Cluster.SD.Etcd.Endpoints, cfg.Cluster.RPC.Client.Nats.Connect)
	case "room":
		if !platform.ModuleOn("room") {
			log.Fatal("modules: invalid module config:\n  - --type room requires module room to be enabled")
		}
		roomLoc, err := room.NewEtcdLocator(splitCSV(os.Getenv("PITAYA_ETCD_ENDPOINTS")))
		if err != nil {
			log.Fatalf("room locator: %v", err)
		}
		defer roomLoc.Close()
		// Groups 与服务发现和目录共用 etcd 时，后台清理过期实例房 Group 与无主旧目录键。
		if slices.Equal(cfg.Groups.Etcd.Endpoints, cfg.Cluster.SD.Etcd.Endpoints) {
			roomLoc.EnableCleanup(cfg.Groups.Etcd.Prefix, cfg.Cluster.SD.Etcd.Prefix, svType)
		}
		rm := registerRoom(app, "connector", platform, roomLoc, builder.SessionPool)
		attachOpsReader(hs, platform, opsParts{room: rm})
		log.Printf("room backend started server_id=%s groups=etcd etcd=%v nats=%s",
			sid, cfg.Cluster.SD.Etcd.Endpoints, cfg.Cluster.RPC.Client.Nats.Connect)
	default:
		registerTypedBackend(app, svType, platform)
		attachOpsReader(hs, platform, opsParts{})
		log.Printf("%s backend started server_id=%s etcd=%v nats=%s need_db=%v",
			svType, sid, cfg.Cluster.SD.Etcd.Endpoints, cfg.Cluster.RPC.Client.Nats.Connect, env.NeedDB(svType))
	}

	hs.SetReady(true)
	app.Start()
}

func registerFrontend(app pitaya.Pitaya, platform *bootstrap.Platform, pool session.SessionPool, cluster bool) {
	svType := "monolith"
	if cluster {
		svType = "connector"
	}
	app.Register(connector.New(app, connDeps(app, platform, svType)),
		component.WithName("connector"),
		component.WithNameFunc(strings.ToLower),
	)
	// 定期复查空闲会话，账户禁用或缺失时踢下线。
	if pool != nil {
		rechecker := sessionx.NewRechecker(pool, sessionx.DefaultRecheckInterval)
		if err := app.RegisterModuleAfter(rechecker, "sessionRecheck"); err != nil {
			log.Fatalf("session recheck module: %v", err)
		}
	}
	// 集群 room.kick 成功后由 connector 清目标会话绑定；内部 RPC，不是客户端路由。
	if cluster && pool != nil && (platform == nil || platform.ModuleOn("room")) {
		app.RegisterRemote(connector.NewSessionRemote(pool),
			component.WithName("session"),
			component.WithNameFunc(strings.ToLower),
		)
	}
}

func registerAccount(app pitaya.Pitaya, platform *bootstrap.Platform) {
	h := account.New(acctDeps(platform))
	app.Register(h,
		component.WithName("account"),
		component.WithNameFunc(strings.ToLower),
	)
}

func registerAccountRemote(app pitaya.Pitaya, platform *bootstrap.Platform) {
	app.RegisterRemote(account.NewRemote(platform.Accounts),
		component.WithName("account"),
		component.WithNameFunc(strings.ToLower),
	)
}

// scaffold:register-funcs:begin
func registerMailbox(app pitaya.Pitaya, platform *bootstrap.Platform) {
	if !platform.ModuleOn("mailbox") {
		return
	}
	h := mailbox.New(mailboxDeps(platform))
	app.Register(h,
		component.WithName("mailbox"),
		component.WithNameFunc(strings.ToLower),
	)
}

func registerFriends(app pitaya.Pitaya, platform *bootstrap.Platform) {
	if !platform.ModuleOn("friends") {
		return
	}
	h := friends.New(friendsDeps(platform))
	app.Register(h,
		component.WithName("friends"),
		component.WithNameFunc(strings.ToLower),
	)
}

func registerInventory(app pitaya.Pitaya, platform *bootstrap.Platform) {
	if !platform.ModuleOn("inventory") {
		return
	}
	h := inventory.New(inventoryDeps(platform))
	app.Register(h,
		component.WithName("inventory"),
		component.WithNameFunc(strings.ToLower),
	)
}

func registerShop(app pitaya.Pitaya, platform *bootstrap.Platform) {
	if !platform.ModuleOn("shop") {
		return
	}
	h := shop.New(shopDeps(platform))
	app.Register(h,
		component.WithName("shop"),
		component.WithNameFunc(strings.ToLower),
	)
}

func registerRoomInvite(app pitaya.Pitaya, platform *bootstrap.Platform, rooms roominvite.RoomGate, push roominvite.Pusher) {
	if !platform.ModuleOn("roominvite") {
		return
	}
	h := roominvite.New(roomInviteDeps(platform, rooms, push))
	app.Register(h,
		component.WithName("roominvite"),
		component.WithNameFunc(strings.ToLower),
	)
}

func registerParty(app pitaya.Pitaya, platform *bootstrap.Platform, rooms party.RoomGate, push party.Pusher) {
	if !platform.ModuleOn("party") {
		return
	}
	h := party.New(partyDeps(platform, rooms, push))
	app.Register(h,
		component.WithName("party"),
		component.WithNameFunc(strings.ToLower),
	)
}

// scaffold:register-funcs:end

// registerTypedBackend 注册脚手架挂到独立 --type 上的 handler。
func registerTypedBackend(app pitaya.Pitaya, svType string, platform *bootstrap.Platform) {
	// scaffold:typed-handlers:begin
	// scaffold:typed-handlers:end
}

func splitCSV(s string) []string {
	raw := strings.Split(s, ",")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func registerRoom(app pitaya.Pitaya, frontendType string, platform *bootstrap.Platform, loc room.Locator, pool session.SessionPool) *room.Room {
	if platform != nil && !platform.ModuleOn("room") {
		return nil
	}
	var cfgGet func() *gencfg.Tables
	if platform != nil && platform.Cfg != nil {
		cfgGet = platform.Cfg.Get
	}
	r := room.New(app, frontendType, cfgGet)
	if loc != nil {
		r.SetLocator(loc)
		if err := room.StartOwnerLease(context.Background(), loc); err != nil {
			log.Fatalf("room locator lease: %v", err)
		}
		// 集群绑定在 connector；room backend 不能直接改 frontend 会话。
		r.SetTargetBindClearer(room.NewClusterTargetBindClearer(app, frontendType))
		// account 的邀请与绑队向 owner 查询已撤销的实例房绑定。
		app.RegisterRemote(room.NewBindRemote(r),
			component.WithName("bind"),
			component.WithNameFunc(strings.ToLower),
		)
	} else if pool != nil {
		r.SetFrontendSessions(pool)
	}
	if err := r.Recover(context.Background()); err != nil {
		log.Fatalf("room recover: %v", err)
	}
	r.StartLocatorKeepAlive()
	if platform != nil {
		r.SetChatLimiter(platform.ChatLimit)
	}
	app.Register(r,
		component.WithName("room"),
		component.WithNameFunc(strings.ToLower),
	)
	return r
}
