package roominvite

import (
	"context"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func testServices(t *testing.T) (*Service, *friends.Service) {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.Migrate(gdb, &Invite{}, &friends.Friendship{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	fr := friends.NewService(friends.NewRepository(gdb), nil)
	return NewService(NewRepository(gdb), fr), fr
}

func befriend(t *testing.T, fr *friends.Service, a, b string) {
	t.Helper()
	ctx := context.Background()
	if _, err := fr.Request(ctx, a, b); err != nil {
		t.Fatalf("request: %v", err)
	}
	if err := fr.Accept(ctx, b, a); err != nil {
		t.Fatalf("accept: %v", err)
	}
}

func TestInviteRequiresAcceptedFriends(t *testing.T) {
	svc, fr := testServices(t)
	ctx := context.Background()

	if _, err := svc.Invite(ctx, "1", "2", "room-a"); err != ErrNotFriend {
		t.Fatalf("stranger: %v", err)
	}

	if _, err := fr.Request(ctx, "1", "2"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Invite(ctx, "1", "2", "room-a"); err != ErrNotFriend {
		t.Fatalf("pending: %v", err)
	}

	if err := fr.Accept(ctx, "2", "1"); err != nil {
		t.Fatal(err)
	}
	inv, err := svc.Invite(ctx, "1", "2", "room-a")
	if err != nil || inv.ID == 0 || inv.RoomID != "room-a" {
		t.Fatalf("invite: %+v err=%v", inv, err)
	}
	again, err := svc.Invite(ctx, "1", "2", "room-a")
	if err != nil || again.ID != inv.ID {
		t.Fatalf("idempotent: %+v err=%v", again, err)
	}
}

func TestAcceptAndList(t *testing.T) {
	svc, fr := testServices(t)
	ctx := context.Background()
	befriend(t, fr, "1", "2")

	if _, err := svc.Accept(ctx, "2", "room-a"); err != ErrNoInvite {
		t.Fatalf("no invite: %v", err)
	}
	if _, err := svc.Invite(ctx, "1", "2", "room-a"); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Accept(ctx, "2", "room-a")
	if err != nil || got.InviterID != "1" {
		t.Fatalf("accept: %+v err=%v", got, err)
	}
	rows, err := svc.List(ctx, "2", 10)
	if err != nil || len(rows) != 1 || rows[0].RoomID != "room-a" {
		t.Fatalf("list: %+v err=%v", rows, err)
	}
	other, err := svc.List(ctx, "1", 10)
	if err != nil || len(other) != 0 {
		t.Fatalf("inviter list: %+v err=%v", other, err)
	}
}

func TestInviteValidation(t *testing.T) {
	svc, _ := testServices(t)
	ctx := context.Background()
	if _, err := svc.Invite(ctx, "", "2", "r"); err != ErrEmptyPlayer {
		t.Fatalf("empty inviter: %v", err)
	}
	if _, err := svc.Invite(ctx, "1", "", "r"); err != ErrEmptyInvitee {
		t.Fatalf("empty invitee: %v", err)
	}
	if _, err := svc.Invite(ctx, "1", "2", ""); err != ErrEmptyRoom {
		t.Fatalf("empty room: %v", err)
	}
	if _, err := svc.Invite(ctx, "1", "1", "r"); err != ErrSelfInvite {
		t.Fatalf("self: %v", err)
	}
}
