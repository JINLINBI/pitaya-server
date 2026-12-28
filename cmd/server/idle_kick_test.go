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
	"github.com/topfreegames/pitaya/v3/pkg/config"
)

func TestKickAfterWriteDeadlineExpired(t *testing.T) {
	mods, err := modules.Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := initTestPlatform(t, mods)
	live := startLiveMonolith(t, p, func(cfg *config.PitayaConfig) {
		cfg.Buffer.Agent.WriteTimeout = 200 * time.Millisecond
	})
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
	if err := p.DB.Model(&domain.Entity{}).Where("id = ?", login.PlayerID).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
	// 等上一次写入留下的写超时过期，模拟空闲连接。
	time.Sleep(400 * time.Millisecond)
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
			t.Fatalf("idle disabled account still connected=%v inLobby=%v", c.ConnectedStatus(), in)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
