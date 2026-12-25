package friends

import (
	"context"
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func handlerWithFriends(t *testing.T) *Handler {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	return New(Deps{Friends: domain.NewService(st.Friends, nil)})
}

func TestFriendsHandlerRequiresBindAndFlow(t *testing.T) {
	h := handlerWithFriends(t)

	if resp, err := h.Request(handlertest.Unbound(), &RequestReq{FriendID: "bob"}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound request: %+v err=%v", resp, err)
	}
	if resp, err := h.Accept(handlertest.Unbound(), &AcceptReq{FromPlayerID: "alice"}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound accept: %+v err=%v", resp, err)
	}
	if resp, err := h.List(handlertest.Unbound()); err != nil || resp.Code != 401 {
		t.Fatalf("unbound list: %+v err=%v", resp, err)
	}
	if resp, err := h.Remove(handlertest.Unbound(), &RemoveReq{FriendID: "bob"}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound remove: %+v err=%v", resp, err)
	}
	if resp, err := h.List(context.Background()); err != nil || resp.Code != 401 {
		t.Fatalf("missing session: %+v err=%v", resp, err)
	}

	alice := handlertest.Bound("alice")
	bob := handlertest.Bound("bob")
	req, err := h.Request(alice, &RequestReq{FriendID: "bob"})
	if err != nil || req.Code != 200 || req.ID == 0 {
		t.Fatalf("request: %+v err=%v", req, err)
	}
	dup, err := h.Request(alice, &RequestReq{FriendID: "bob"})
	if err != nil || dup.Code != 409 {
		t.Fatalf("dup request: %+v err=%v", dup, err)
	}

	pending, err := h.List(bob)
	if err != nil || pending.Code != 200 || len(pending.Friendships) != 1 || pending.Friendships[0].Status != "pending" {
		t.Fatalf("bob pending list: %+v err=%v", pending, err)
	}

	acc, err := h.Accept(bob, &AcceptReq{FromPlayerID: "alice"})
	if err != nil || acc.Code != 200 {
		t.Fatalf("accept: %+v err=%v", acc, err)
	}
	listed, err := h.List(alice)
	if err != nil || listed.Code != 200 || len(listed.Friendships) != 1 || listed.Friendships[0].Status != "accepted" {
		t.Fatalf("alice list: %+v err=%v", listed, err)
	}

	other, err := h.List(handlertest.Bound("carol"))
	if err != nil || other.Code != 200 || len(other.Friendships) != 0 {
		t.Fatalf("carol should see empty: %+v err=%v", other, err)
	}

	removed, err := h.Remove(alice, &RemoveReq{FriendID: "bob"})
	if err != nil || removed.Code != 200 {
		t.Fatalf("remove: %+v err=%v", removed, err)
	}
	after, err := h.List(alice)
	if err != nil || after.Code != 200 || len(after.Friendships) != 0 {
		t.Fatalf("after remove: %+v err=%v", after, err)
	}
}
