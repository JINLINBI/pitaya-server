package main

import "testing"

func TestNewRouterMonolithPassthrough(t *testing.T) {
	rt := newRouter(false)
	if got := rt("account.register"); got != "account.register" {
		t.Fatalf("got %q", got)
	}
}

func TestNewRouterClusterPrefixes(t *testing.T) {
	rt := newRouter(true)
	cases := map[string]string{
		"account.register":  "account.account.register",
		"account.login":     "account.account.login",
		"mailbox.send":      "account.mailbox.send",
		"mailbox.list":      "account.mailbox.list",
		"mailbox.claim":     "account.mailbox.claim",
		"friends.request":   "account.friends.request",
		"friends.list":      "account.friends.list",
		"inventory.grant":   "account.inventory.grant",
		"inventory.list":    "account.inventory.list",
		"shop.list":         "account.shop.list",
		"shop.buy":          "account.shop.buy",
		"roominvite.invite": "account.roominvite.invite",
		"roominvite.accept": "account.roominvite.accept",
		"party.create":      "account.party.create",
		"party.enter":       "account.party.enter",
		"party.leave":       "account.party.leave",
		"room.join":         "room.room.join",
		"room.message":      "room.room.message",
		"connector.bind":    "connector.bind",
		"connector.login":   "connector.login",
	}
	for in, want := range cases {
		if got := rt(in); got != want {
			t.Fatalf("%s: want %q got %q", in, want, got)
		}
	}
	for _, pair := range independentServices {
		if len(pair) != 2 {
			t.Fatalf("independentServices entry: %v", pair)
		}
		short := pair[0] + ".ping"
		want := pair[1] + "." + pair[0] + ".ping"
		if got := rt(short); got != want {
			t.Fatalf("%s: want %q got %q", short, want, got)
		}
	}
}
