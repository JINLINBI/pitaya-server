package friends

import (
	"context"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/platform/db"
)

func testService(t *testing.T) *Service {
	t.Helper()
	gdb, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.Migrate(gdb, &Friendship{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return NewService(NewRepository(gdb), nil)
}

func TestRequestAcceptListRemove(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()

	m, err := svc.Request(ctx, "1", "2")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if m.ID == 0 || m.Status != StatusPending {
		t.Fatalf("unexpected friendship: %+v", m)
	}

	if _, err := svc.Request(ctx, "1", "2"); err != ErrAlreadyExists {
		t.Fatalf("want already exists, got %v", err)
	}
	if _, err := svc.Request(ctx, "2", "1"); err != ErrAlreadyExists {
		t.Fatalf("want reverse already exists, got %v", err)
	}

	if err := svc.Accept(ctx, "2", "1"); err != nil {
		t.Fatalf("accept: %v", err)
	}

	list, err := svc.List(ctx, "1", 10)
	if err != nil || len(list) != 1 || list[0].Status != StatusAccepted {
		t.Fatalf("list: %v rows=%+v", err, list)
	}
	list2, err := svc.List(ctx, "2", 10)
	if err != nil || len(list2) != 1 {
		t.Fatalf("list friend: %v len=%d", err, len(list2))
	}

	if err := svc.Remove(ctx, "1", "2"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	list, err = svc.List(ctx, "1", 10)
	if err != nil || len(list) != 0 {
		t.Fatalf("after remove: %v len=%d", err, len(list))
	}
}

func TestRequestValidation(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if _, err := svc.Request(ctx, "", "2"); err != ErrEmptyPlayer {
		t.Fatalf("want empty player, got %v", err)
	}
	if _, err := svc.Request(ctx, "1", ""); err != ErrEmptyFriend {
		t.Fatalf("want empty friend, got %v", err)
	}
	if _, err := svc.Request(ctx, "1", "1"); err != ErrSelfFriend {
		t.Fatalf("want self friend, got %v", err)
	}
}

func TestAcceptNotFound(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()
	if err := svc.Accept(ctx, "2", "1"); err != ErrNotFound {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestAcceptedRequiresAcceptedPair(t *testing.T) {
	svc := testService(t)
	ctx := context.Background()

	ok, err := svc.Accepted(ctx, "1", "2")
	if err != nil || ok {
		t.Fatalf("stranger: ok=%v err=%v", ok, err)
	}

	if _, err := svc.Request(ctx, "1", "2"); err != nil {
		t.Fatalf("request: %v", err)
	}
	ok, err = svc.Accepted(ctx, "1", "2")
	if err != nil || ok {
		t.Fatalf("pending: ok=%v err=%v", ok, err)
	}
	ok, err = svc.Accepted(ctx, "2", "1")
	if err != nil || ok {
		t.Fatalf("pending reverse: ok=%v err=%v", ok, err)
	}

	if err := svc.Accept(ctx, "2", "1"); err != nil {
		t.Fatalf("accept: %v", err)
	}
	ok, err = svc.Accepted(ctx, "1", "2")
	if err != nil || !ok {
		t.Fatalf("accepted: ok=%v err=%v", ok, err)
	}
	ok, err = svc.Accepted(ctx, "2", "1")
	if err != nil || !ok {
		t.Fatalf("accepted reverse: ok=%v err=%v", ok, err)
	}

	ok, err = svc.Accepted(ctx, "1", "1")
	if err != nil || ok {
		t.Fatalf("self is not a friendship: ok=%v err=%v", ok, err)
	}
	if _, err := svc.Accepted(ctx, "", "2"); err != ErrEmptyPlayer {
		t.Fatalf("empty player: %v", err)
	}
	if _, err := svc.Accepted(ctx, "1", ""); err != ErrEmptyFriend {
		t.Fatalf("empty friend: %v", err)
	}
}
