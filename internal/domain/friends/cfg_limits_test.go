package friends

import (
	"context"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func TestFriendLimitRespectsCfgReload(t *testing.T) {
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Friendship{}); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(gdb)

	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(&gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{
		MinUsernameLen: 3, MaxUsernameLen: 32, MaxFriends: 1,
		MaxMailboxTitleLen: 64, MaxMailboxBodyLen: 1024, MaxMailboxMessages: 100,
		DefaultListLimit: 50, MaxLobbyMembers: 200, MaxChatMessageLen: 256,
	}})
	svc := NewService(repo, func() *gencfg.Tables { return ptr.Load() })
	ctx := context.Background()

	if _, err := svc.Request(ctx, "p1", "a"); err != nil {
		t.Fatalf("first request: %v", err)
	}
	if err := svc.Accept(ctx, "a", "p1"); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if _, err := svc.Request(ctx, "p1", "b"); err != ErrFriendLimit {
		t.Fatalf("want friend limit, got %v", err)
	}

	// 热更抬高上限后应允许再申请。
	ptr.Store(&gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{
		MinUsernameLen: 3, MaxUsernameLen: 32, MaxFriends: 5,
		MaxMailboxTitleLen: 64, MaxMailboxBodyLen: 1024, MaxMailboxMessages: 100,
		DefaultListLimit: 50, MaxLobbyMembers: 200, MaxChatMessageLen: 256,
	}})
	if _, err := svc.Request(ctx, "p1", "b"); err != nil {
		t.Fatalf("after reload: %v", err)
	}
}
