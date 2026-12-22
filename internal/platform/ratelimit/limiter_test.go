package ratelimit

import (
	"testing"
	"time"
)

func TestAllowWindow(t *testing.T) {
	l := New(2, time.Minute)
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	if !l.Allow("alice") || !l.Allow("alice") {
		t.Fatal("first two should pass")
	}
	if l.Allow("alice") {
		t.Fatal("third should be limited")
	}
	if !l.Allow("bob") {
		t.Fatal("other key should pass")
	}
	now = now.Add(time.Minute + time.Second)
	if !l.Allow("alice") {
		t.Fatal("after window should pass")
	}
}

func TestDisabled(t *testing.T) {
	l := New(0, time.Minute)
	if !l.Disabled() || !l.Allow("x") {
		t.Fatal("limit 0 should disable")
	}
	var nilL *Limiter
	if !nilL.Allow("x") {
		t.Fatal("nil limiter should allow")
	}
}
