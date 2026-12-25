package mailbox

import (
	"context"
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func TestMailboxLimitsRespectCfgReload(t *testing.T) {
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(gdb, &Message{}); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(gdb)

	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(&gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{
		MinUsernameLen: 3, MaxUsernameLen: 32, MaxFriends: 50,
		MaxMailboxTitleLen: 8, MaxMailboxBodyLen: 16, MaxMailboxMessages: 1,
		DefaultListLimit: 50, MaxLobbyMembers: 200, MaxChatMessageLen: 256,
	}})
	svc := NewService(repo, func() *gencfg.Tables { return ptr.Load() }, nil, nil)
	ctx := context.Background()

	if _, err := svc.Send(ctx, SendInput{PlayerID: "1", Title: "hi", Body: "body"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if _, err := svc.Send(ctx, SendInput{PlayerID: "1", Title: "hi2", Body: "body2"}); err != ErrMailboxFull {
		t.Fatalf("want full, got %v", err)
	}
	if _, err := svc.Send(ctx, SendInput{PlayerID: "1", Title: "toolongtitle", Body: "x"}); err != ErrInvalidTitle {
		t.Fatalf("want title err, got %v", err)
	}

	ptr.Store(&gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{
		MinUsernameLen: 3, MaxUsernameLen: 32, MaxFriends: 50,
		MaxMailboxTitleLen: 64, MaxMailboxBodyLen: 1024, MaxMailboxMessages: 10,
		DefaultListLimit: 50, MaxLobbyMembers: 200, MaxChatMessageLen: 256,
	}})
	if _, err := svc.Send(ctx, SendInput{PlayerID: "1", Title: "after-reload", Body: "ok"}); err != nil {
		t.Fatalf("after reload: %v", err)
	}
}
