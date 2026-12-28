package main

import (
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/JINLINBI/pitaya-server/internal/bootstrap"
	"github.com/JINLINBI/pitaya-server/internal/modules"
	"github.com/JINLINBI/pitaya-server/internal/serverwire"
	"github.com/JINLINBI/pitaya-server/internal/services/party"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/services/roominvite"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/sirupsen/logrus"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/acceptor"
	"github.com/topfreegames/pitaya/v3/pkg/client"
	"github.com/topfreegames/pitaya/v3/pkg/config"
)

func testRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func initTestPlatform(t *testing.T, mods *modules.Set) *bootstrap.Platform {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DATABASE_DSN", filepath.Join(dir, "pitaya.db"))
	t.Setenv("DATABASE_DRIVER", "sqlite")
	t.Setenv("LUBAN_DATA_DIR", filepath.Join(testRepoRoot(t), "data", "cfg"))
	t.Setenv("AUTH_JWT_SECRET", "dev-secret-for-tests")
	t.Setenv("PITAYA_SERVER_ID", fmt.Sprintf("test-%d", time.Now().UnixNano()))
	p, err := bootstrap.Init("monolith", false, mods)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

type liveMonolith struct {
	app  pitaya.Pitaya
	addr string
}

func startLiveMonolith(t *testing.T, platform *bootstrap.Platform, opts ...func(*config.PitayaConfig)) *liveMonolith {
	t.Helper()
	port := freePort(t)
	cfg := config.NewDefaultPitayaConfig()
	for _, opt := range opts {
		opt(cfg)
	}
	serverwire.ApplyDrain(cfg, platform.Settings.DrainTimeout)
	builder := pitaya.NewDefaultBuilder(true, "connector", pitaya.Standalone, map[string]string{}, *cfg)
	acc := sessionx.WrapAcceptor(acceptor.NewTCPAcceptor(fmt.Sprintf("127.0.0.1:%d", port)))
	builder.AddAcceptor(acc)
	attachGroups(builder, false, cfg)
	applyServerIdentity(builder, "connector", 0)

	var app pitaya.Pitaya
	if platform.ModuleOn("room") {
		room.AttachFrontendLeaveHook(builder.SessionPool, &app)
	}
	app = builder.Build()
	attachAccountGate(app, platform, "monolith")
	t.Cleanup(func() {
		sessionx.SetAccountGate(nil)
		sessionx.SetDemoLogin(false)
	})
	registerFrontend(app, platform, builder.SessionPool, false)
	registerAccount(app, platform)
	registerMailbox(app, platform)
	registerFriends(app, platform)
	registerInventory(app, platform)
	registerShop(app, platform)
	rm := registerRoom(app, "connector", platform, nil, builder.SessionPool)
	registerRoomInvite(app, platform, roominvite.NewLocalGate(rm), app)
	registerParty(app, platform, party.NewLocalGate(rm), app)

	go app.Start()
	t.Cleanup(func() { app.Shutdown() })

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if app.IsRunning() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !app.IsRunning() {
		t.Fatal("monolith did not start")
	}
	return &liveMonolith{app: app, addr: fmt.Sprintf("127.0.0.1:%d", port)}
}

func documentedRoutes(t *testing.T, app pitaya.Pitaya) map[string]struct{} {
	t.Helper()
	docs, err := app.Documentation(false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(docs["handlers"])
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	out := map[string]struct{}{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch n := v.(type) {
		case map[string]any:
			for k, child := range n {
				next := k
				if prefix != "" {
					next = prefix + "." + k
				}
				walk(next, child)
			}
		default:
			if prefix != "" {
				out[strings.ToLower(prefix)] = struct{}{}
			}
		}
	}
	walk("", tree)
	return out
}

func hasRoute(routes map[string]struct{}, short string) bool {
	short = strings.ToLower(short)
	if _, ok := routes[short]; ok {
		return true
	}
	needle := "." + short + "."
	suffix := "." + short
	for r := range routes {
		if r == short || strings.Contains(r, needle) || strings.HasSuffix(r, suffix) || strings.HasPrefix(r, short+".") {
			return true
		}
	}
	return false
}

func requestRoute(t *testing.T, addr, route string, body []byte) (data []byte, unknown bool, err error) {
	t.Helper()
	c := client.New(logrus.ErrorLevel, 5*time.Second)
	if err := c.ConnectTo(addr); err != nil {
		return nil, false, err
	}
	defer c.Disconnect()
	id, err := c.SendRequest(route, body)
	if err != nil {
		return nil, false, err
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			return nil, false, fmt.Errorf("timeout waiting for %s", route)
		case msg := <-c.MsgChannel():
			if msg == nil || msg.ID != id {
				continue
			}
			payload := string(msg.Data)
			if msg.Err && (strings.Contains(payload, "PIT-404") || strings.Contains(payload, "not found")) {
				return msg.Data, true, nil
			}
			return msg.Data, false, nil
		}
	}
}

var currentSampleRoutes = []string{
	"account.register",
	"account.login",
	"connector.bind",
	"mailbox.send",
	"mailbox.list",
	"mailbox.markread",
	"mailbox.claim",
	"friends.request",
	"friends.accept",
	"friends.list",
	"friends.remove",
	"inventory.grant",
	"inventory.list",
	"inventory.consume",
	"shop.list",
	"shop.buy",
	"roominvite.invite",
	"roominvite.list",
	"roominvite.accept",
	"party.create",
	"party.invite",
	"party.accept",
	"party.get",
	"party.leave",
	"party.enter",
	"room.join",
	"room.message",
	"room.create",
	"room.lookup",
	"room.enter",
	"room.say",
	"room.exit",
	"room.kick",
}

func TestRoomTypeWithRoomOffFailsStartup(t *testing.T) {
	t.Setenv("PITAYA_MODULE_ROOM", "0")
	t.Setenv("PITAYA_MODULE_ROOMINVITE", "0")
	t.Setenv("PITAYA_MODULE_PARTY", "0")
	mods, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := modules.ValidateProcess("room", mods); err == nil {
		t.Fatal("--type room with room off should fail startup")
	} else if !strings.Contains(err.Error(), "--type room requires module room") {
		t.Fatalf("error: %v", err)
	}
}

func TestDefaultAllOnRegistersCurrentRoutes(t *testing.T) {
	p := initTestPlatform(t, modules.AllOn())
	live := startLiveMonolith(t, p)
	routes := documentedRoutes(t, live.app)
	if len(routes) == 0 {
		t.Fatal("no documented handlers")
	}
	for _, r := range currentSampleRoutes {
		if !hasRoute(routes, r) {
			t.Errorf("default all-on missing route %s (have %v)", r, keys(routes))
		}
	}

	data, unknown, err := requestRoute(t, live.addr, "shop.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	if unknown {
		t.Fatalf("shop.list should be registered, got unknown route: %s", data)
	}
}

func TestDisabledSampleModuleRoutesAreUnknown(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		gone    []string
		liveOff string
		stay    []string
		liveOn  string
	}{
		{
			name:    "mailbox",
			env:     map[string]string{"PITAYA_MODULE_MAILBOX": "0"},
			gone:    []string{"mailbox.send", "mailbox.list", "mailbox.markread", "mailbox.claim"},
			liveOff: "mailbox.list",
			stay:    []string{"account.register", "connector.bind", "friends.list", "shop.list", "room.join"},
			liveOn:  "shop.list",
		},
		{
			name: "friends",
			env: map[string]string{
				"PITAYA_MODULE_FRIENDS":    "0",
				"PITAYA_MODULE_ROOMINVITE": "0",
			},
			gone:    []string{"friends.request", "friends.accept", "friends.list", "friends.remove"},
			liveOff: "friends.list",
			stay:    []string{"account.register", "connector.bind", "mailbox.send", "shop.list", "room.join"},
			liveOn:  "mailbox.send",
		},
		{
			name: "inventory",
			env: map[string]string{
				"PITAYA_MODULE_INVENTORY": "0",
				"PITAYA_MODULE_SHOP":      "0",
			},
			gone:    []string{"inventory.grant", "inventory.list", "inventory.consume"},
			liveOff: "inventory.list",
			stay:    []string{"account.register", "connector.bind", "mailbox.send", "friends.list", "room.join"},
			liveOn:  "mailbox.list",
		},
		{
			name:    "shop",
			env:     map[string]string{"PITAYA_MODULE_SHOP": "0"},
			gone:    []string{"shop.list", "shop.buy"},
			liveOff: "shop.list",
			stay:    []string{"account.register", "connector.bind", "inventory.list", "mailbox.send", "room.join"},
			liveOn:  "inventory.list",
		},
		{
			name:    "roominvite",
			env:     map[string]string{"PITAYA_MODULE_ROOMINVITE": "0"},
			gone:    []string{"roominvite.invite", "roominvite.list", "roominvite.accept"},
			liveOff: "roominvite.list",
			stay:    []string{"account.register", "connector.bind", "friends.list", "party.get", "room.join"},
			liveOn:  "party.get",
		},
		{
			name:    "party",
			env:     map[string]string{"PITAYA_MODULE_PARTY": "0"},
			gone:    []string{"party.create", "party.invite", "party.accept", "party.get", "party.leave", "party.enter"},
			liveOff: "party.get",
			stay:    []string{"account.register", "connector.bind", "roominvite.list", "room.join", "mailbox.send"},
			liveOn:  "roominvite.list",
		},
		{
			name: "room",
			env: map[string]string{
				"PITAYA_MODULE_ROOM":       "0",
				"PITAYA_MODULE_ROOMINVITE": "0",
				"PITAYA_MODULE_PARTY":      "0",
			},
			gone:    []string{"room.join", "room.message", "room.create", "room.lookup", "room.enter", "room.say", "room.exit", "room.kick"},
			liveOff: "room.join",
			stay:    []string{"account.register", "connector.bind", "mailbox.send", "shop.list", "friends.list"},
			liveOn:  "shop.list",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			mods, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if mods.Enabled(tc.name) {
				t.Fatalf("%s should be off", tc.name)
			}
			p := initTestPlatform(t, mods)
			live := startLiveMonolith(t, p)
			routes := documentedRoutes(t, live.app)
			for _, r := range tc.gone {
				if hasRoute(routes, r) {
					t.Errorf("disabled %s should be absent: %s (have %v)", tc.name, r, keys(routes))
				}
			}
			for _, r := range tc.stay {
				if !hasRoute(routes, r) {
					t.Errorf("route %s should stay when %s is off: %v", r, tc.name, keys(routes))
				}
			}

			data, unknown, err := requestRoute(t, live.addr, tc.liveOff, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !unknown {
				t.Fatalf("disabled %s should look like unknown route, got %s", tc.liveOff, data)
			}

			data, unknown, err = requestRoute(t, live.addr, tc.liveOn, nil)
			if err != nil {
				t.Fatal(err)
			}
			if unknown {
				t.Fatalf("enabled %s should stay registered, got unknown: %s", tc.liveOn, data)
			}

			data, unknown, err = requestRoute(t, live.addr, "account.login", []byte(`{"username":"nobody","password":"secret"}`))
			if err != nil {
				t.Fatal(err)
			}
			if unknown {
				t.Fatalf("account.login should stay registered, got unknown: %s", data)
			}
		})
	}
}

func TestShopOffRemovesShopRoutes(t *testing.T) {
	t.Setenv("PITAYA_MODULE_SHOP", "0")
	mods, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := initTestPlatform(t, mods)
	if p.Shop != nil {
		t.Fatal("shop service should not be constructed")
	}
	live := startLiveMonolith(t, p)
	routes := documentedRoutes(t, live.app)
	if hasRoute(routes, "shop.list") || hasRoute(routes, "shop.buy") {
		t.Fatalf("shop routes should be absent: %v", keys(routes))
	}
	for _, r := range []string{"account.register", "connector.bind", "inventory.list", "mailbox.send", "room.join"} {
		if !hasRoute(routes, r) {
			t.Errorf("unrelated route %s should stay: %v", r, keys(routes))
		}
	}

	data, unknown, err := requestRoute(t, live.addr, "shop.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !unknown {
		t.Fatalf("disabled shop.list should look like unknown route, got %s", data)
	}

	data, unknown, err = requestRoute(t, live.addr, "account.login", []byte(`{"username":"nobody","password":"secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	if unknown {
		t.Fatalf("account.login should stay registered, got unknown: %s", data)
	}
}

func keys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
