package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/modules"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/sirupsen/logrus"
	"github.com/topfreegames/pitaya/v3/pkg/client"
)

func liveCall(t *testing.T, c *client.Client, route string, body []byte) int {
	t.Helper()
	id, err := c.SendRequest(route, body)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("timeout waiting for %s", route)
		case msg := <-c.MsgChannel():
			if msg == nil || msg.ID != id {
				continue
			}
			var resp struct {
				Code int `json:"code"`
			}
			if err := json.Unmarshal(msg.Data, &resp); err != nil {
				t.Fatalf("%s: %s", route, msg.Data)
			}
			return resp.Code
		}
	}
}

func liveClient(t *testing.T, addr string) *client.Client {
	t.Helper()
	c := client.New(logrus.ErrorLevel, 5*time.Second)
	if err := c.ConnectTo(addr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Disconnect)
	return c
}

func TestDisabledAccountIsKickedFromLobby(t *testing.T) {
	mods, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := initTestPlatform(t, mods)
	live := startLiveMonolith(t, p)
	ctx := context.Background()
	if _, err := p.Accounts.Register(ctx, "alice", "secret1"); err != nil {
		t.Fatal(err)
	}
	login, err := p.Accounts.Login(ctx, "alice", "secret1")
	if err != nil {
		t.Fatal(err)
	}

	c := liveClient(t, live.addr)
	bind, _ := json.Marshal(map[string]string{"token": login.Token})
	if code := liveCall(t, c, "connector.bind", bind); code != 200 {
		t.Fatalf("bind code=%d", code)
	}
	if code := liveCall(t, c, "room.join", nil); code != 200 {
		t.Fatalf("join code=%d", code)
	}
	if in, err := live.app.GroupContainsMember(ctx, room.LobbyGroup, login.PlayerID); err != nil || !in {
		t.Fatalf("expected lobby member: in=%v err=%v", in, err)
	}

	if err := p.DB.Model(&domain.Entity{}).Where("id = ?", login.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendRequest("mailbox.list", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		in, _ := live.app.GroupContainsMember(ctx, room.LobbyGroup, login.PlayerID)
		if !in && !c.ConnectedStatus() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("disabled account still connected=%v inLobby=%v", c.ConnectedStatus(), in)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDemoLoginWorksWhenEnabled(t *testing.T) {
	t.Setenv("ALLOW_DEMO_LOGIN", "1")
	mods, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := initTestPlatform(t, mods)
	live := startLiveMonolith(t, p)
	c := liveClient(t, live.addr)
	if code := liveCall(t, c, "connector.login", []byte(`{"username":"1"}`)); code != 200 {
		t.Fatalf("demo login code=%d", code)
	}
	if code := liveCall(t, c, "room.join", nil); code != 200 {
		t.Fatalf("demo join code=%d", code)
	}
	if in, err := live.app.GroupContainsMember(context.Background(), room.LobbyGroup, "demo:1"); err != nil || !in {
		t.Fatalf("expected demo:1 in lobby: in=%v err=%v", in, err)
	}
}
