package friends

import (
	"context"
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

const (
	aliceID = "1"
	bobID   = "2"
	carolID = "3"
)

func handlerWithFriends(t *testing.T) *Handler {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	handlertest.UseAccounts(t, st.Accounts, aliceID, bobID, carolID)
	return New(Deps{Friends: domain.NewService(st.Friends, nil)})
}

func TestFriendsHandlerRequiresBindAndFlow(t *testing.T) {
	h := handlerWithFriends(t)

	if resp, err := h.Request(handlertest.Unbound(), &RequestReq{FriendID: bobID}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound request: %+v err=%v", resp, err)
	}
	if resp, err := h.Accept(handlertest.Unbound(), &AcceptReq{FromPlayerID: aliceID}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound accept: %+v err=%v", resp, err)
	}
	if resp, err := h.List(handlertest.Unbound()); err != nil || resp.Code != 401 {
		t.Fatalf("unbound list: %+v err=%v", resp, err)
	}
	if resp, err := h.Remove(handlertest.Unbound(), &RemoveReq{FriendID: bobID}); err != nil || resp.Code != 401 {
		t.Fatalf("unbound remove: %+v err=%v", resp, err)
	}
	if resp, err := h.List(context.Background()); err != nil || resp.Code != 401 {
		t.Fatalf("missing session: %+v err=%v", resp, err)
	}

	alice := handlertest.Bound(aliceID)
	bob := handlertest.Bound(bobID)
	req, err := h.Request(alice, &RequestReq{FriendID: bobID})
	if err != nil || req.Code != 200 || req.ID == 0 {
		t.Fatalf("request: %+v err=%v", req, err)
	}
	dup, err := h.Request(alice, &RequestReq{FriendID: bobID})
	if err != nil || dup.Code != 409 {
		t.Fatalf("dup request: %+v err=%v", dup, err)
	}

	pending, err := h.List(bob)
	if err != nil || pending.Code != 200 || len(pending.Friendships) != 1 || pending.Friendships[0].Status != "pending" {
		t.Fatalf("bob pending list: %+v err=%v", pending, err)
	}

	acc, err := h.Accept(bob, &AcceptReq{FromPlayerID: aliceID})
	if err != nil || acc.Code != 200 {
		t.Fatalf("accept: %+v err=%v", acc, err)
	}
	listed, err := h.List(alice)
	if err != nil || listed.Code != 200 || len(listed.Friendships) != 1 || listed.Friendships[0].Status != "accepted" {
		t.Fatalf("alice list: %+v err=%v", listed, err)
	}

	other, err := h.List(handlertest.Bound(carolID))
	if err != nil || other.Code != 200 || len(other.Friendships) != 0 {
		t.Fatalf("carol should see empty: %+v err=%v", other, err)
	}

	removed, err := h.Remove(alice, &RemoveReq{FriendID: bobID})
	if err != nil || removed.Code != 200 {
		t.Fatalf("remove: %+v err=%v", removed, err)
	}
	after, err := h.List(alice)
	if err != nil || after.Code != 200 || len(after.Friendships) != 0 {
		t.Fatalf("after remove: %+v err=%v", after, err)
	}
}

func TestFriendsHandlerRejectsDisabledAccount(t *testing.T) {
	h := handlerWithFriends(t)
	handlertest.UseDisabledAccounts(t, aliceID)
	ctx := handlertest.Bound(aliceID)
	handlertest.DisabledCheck(t, "request")(h.Request(ctx, &RequestReq{FriendID: bobID}))
	handlertest.DisabledCheck(t, "accept")(h.Accept(ctx, &AcceptReq{FromPlayerID: bobID}))
	handlertest.DisabledCheck(t, "list")(h.List(ctx))
	handlertest.DisabledCheck(t, "remove")(h.Remove(ctx, &RemoveReq{FriendID: bobID}))
}
