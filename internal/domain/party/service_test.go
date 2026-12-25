package party

import (
	"context"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func testService(t *testing.T) *Service {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.Migrate(gdb, &Party{}, &Member{}, &Invite{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return NewService(NewRepository(gdb), nil)
}

func TestCreateGetLeaveDisband(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()

	p, err := svc.Create(ctx, "alice")
	if err != nil || p.ID == "" || p.LeaderID != "alice" || len(p.Members) != 1 {
		t.Fatalf("create: %+v err=%v", p, err)
	}
	if _, err := svc.Create(ctx, "alice"); err != ErrAlreadyInParty {
		t.Fatalf("dup create: %v", err)
	}

	inv, err := svc.Invite(ctx, "alice", "bob")
	if err != nil || inv.PartyID != p.ID {
		t.Fatalf("invite: %+v err=%v", inv, err)
	}
	joined, err := svc.Accept(ctx, "bob", p.ID)
	if err != nil || len(joined.Members) != 2 {
		t.Fatalf("accept: %+v err=%v", joined, err)
	}
	got, err := svc.Get(ctx, "bob")
	if err != nil || got.ID != p.ID || got.LeaderID != "alice" {
		t.Fatalf("get: %+v err=%v", got, err)
	}

	disbanded, err := svc.Leave(ctx, "bob")
	if err != nil || disbanded {
		t.Fatalf("member leave: disbanded=%v err=%v", disbanded, err)
	}
	after, err := svc.Get(ctx, "alice")
	if err != nil || len(after.Members) != 1 {
		t.Fatalf("after member leave: %+v err=%v", after, err)
	}

	if _, err := svc.Invite(ctx, "alice", "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, "carol", p.ID); err != nil {
		t.Fatal(err)
	}
	disbanded, err = svc.Leave(ctx, "alice")
	if err != nil || !disbanded {
		t.Fatalf("leader leave: disbanded=%v err=%v", disbanded, err)
	}
	if _, err := svc.Get(ctx, "carol"); err != ErrNotInParty {
		t.Fatalf("carol after disband: %v", err)
	}
	if _, err := svc.Accept(ctx, "carol", p.ID); err != ErrNoInvite {
		t.Fatalf("accept after disband: %v", err)
	}
	if _, err := svc.Create(ctx, "carol"); err != nil {
		t.Fatalf("create after disband: %v", err)
	}
}

func TestRejectsOneParty(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	a, err := svc.Create(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Create(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Invite(ctx, "a", "b"); err != ErrAlreadyInParty {
		t.Fatalf("invite in-party: %v", err)
	}
	if _, err := svc.Invite(ctx, "b", "c"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, "c", b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Invite(ctx, "a", "c"); err != ErrAlreadyInParty {
		t.Fatalf("invite joined: %v", err)
	}
	if _, err := svc.Invite(ctx, "a", "d"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, "c", a.ID); err != ErrAlreadyInParty {
		t.Fatalf("accept while in other party: %v", err)
	}
	if _, err := svc.Accept(ctx, "d", b.ID); err != ErrNoInvite {
		t.Fatalf("accept without invite: %v", err)
	}
}

func TestInviteLeaderOnlyAndFull(t *testing.T) {
	svc := NewService(testService(t).repo, func() *gencfg.Tables {
		return &gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{MaxInstanceMembers: 2}}
	})
	ctx := context.Background()
	p, err := svc.Create(ctx, "lead")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Invite(ctx, "lead", "m1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, "m1", p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Invite(ctx, "m1", "m2"); err != ErrNotLeader {
		t.Fatalf("member invite: %v", err)
	}
	if _, err := svc.Invite(ctx, "lead", "m2"); err != ErrPartyFull {
		t.Fatalf("full: %v", err)
	}
}

func TestBindRoomLeaderOnly(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	p, err := svc.Create(ctx, "lead")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Invite(ctx, "lead", "mem"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, "mem", p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BindRoom(ctx, "mem", "room-1"); err != ErrNotLeader {
		t.Fatalf("member bind: %v", err)
	}
	got, err := svc.BindRoom(ctx, "lead", "room-1")
	if err != nil || got.RoomID != "room-1" {
		t.Fatalf("bind: %+v err=%v", got, err)
	}
	view, err := svc.Get(ctx, "mem")
	if err != nil || view.RoomID != "room-1" {
		t.Fatalf("member get room: %+v err=%v", view, err)
	}
}

func TestValidation(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.Create(ctx, ""); err != ErrEmptyPlayer {
		t.Fatalf("empty create: %v", err)
	}
	if _, err := svc.Invite(ctx, "", "b"); err != ErrEmptyPlayer {
		t.Fatalf("empty leader: %v", err)
	}
	if _, err := svc.Create(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Invite(ctx, "a", ""); err != ErrEmptyInvitee {
		t.Fatalf("empty invitee: %v", err)
	}
	if _, err := svc.Invite(ctx, "a", "a"); err != ErrSelfInvite {
		t.Fatalf("self: %v", err)
	}
	if _, err := svc.Accept(ctx, "b", ""); err != ErrEmptyParty {
		t.Fatalf("empty party: %v", err)
	}
	if _, err := svc.BindRoom(ctx, "a", ""); err != ErrEmptyRoom {
		t.Fatalf("empty room: %v", err)
	}
	if _, err := svc.Leave(ctx, "nobody"); err != ErrNotInParty {
		t.Fatalf("leave none: %v", err)
	}
}
