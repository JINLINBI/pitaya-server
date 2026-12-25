package connector

import (
	"context"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

func TestClearInstBindClearsFrontendSessionSnapshot(t *testing.T) {
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, true)
	if err := s.Bind(context.Background(), "bob"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(room.SessionInstRoomID, "room-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(room.SessionInstServerID, "room-10"); err != nil {
		t.Fatal(err)
	}

	remote := NewSessionRemote(pool)
	resp, err := remote.ClearInstBind(context.Background(), &sessionpb.ClearInstBindReq{Uid: "bob", RoomId: "room-1"})
	if err != nil || resp.Code != 200 {
		t.Fatalf("clear bind: %+v err=%v", resp, err)
	}
	if got := s.Get(room.SessionInstRoomID); got != "" {
		t.Fatalf("connector snapshot must clear SessionInstRoomID, got %v", got)
	}
	if got := s.Get(room.SessionInstServerID); got != "" {
		t.Fatalf("connector snapshot must clear SessionInstServerID, got %v", got)
	}
}

func TestClearInstBindMissingSessionIsOK(t *testing.T) {
	remote := NewSessionRemote(session.NewSessionPool())
	resp, err := remote.ClearInstBind(context.Background(), &sessionpb.ClearInstBindReq{Uid: "bob", RoomId: "room-1"})
	if err != nil || resp.Code != 200 {
		t.Fatalf("missing session should ack: %+v err=%v", resp, err)
	}
}

func TestClearInstBindLeavesOtherRoom(t *testing.T) {
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, true)
	if err := s.Bind(context.Background(), "bob"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(room.SessionInstRoomID, "room-other"); err != nil {
		t.Fatal(err)
	}
	remote := NewSessionRemote(pool)
	resp, err := remote.ClearInstBind(context.Background(), &sessionpb.ClearInstBindReq{Uid: "bob", RoomId: "room-1"})
	if err != nil || resp.Code != 200 {
		t.Fatalf("other room: %+v err=%v", resp, err)
	}
	if got := s.Get(room.SessionInstRoomID); got != "room-other" {
		t.Fatalf("must not clear a different room bind, got %v", got)
	}
}
