package serverwire

import (
	"testing"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/config"
)

func TestResolveServerIDPriority(t *testing.T) {
	t.Setenv("PITAYA_SERVER_ID", "room-a")
	t.Setenv("PITAYA_SERVER_SERIAL", "room-b")
	id, err := ResolveServerID("room", 10)
	if err != nil {
		t.Fatal(err)
	}
	if id != "room-a" {
		t.Fatalf("want PITAYA_SERVER_ID, got %q", id)
	}
}

func TestResolveServerIDSerialFallback(t *testing.T) {
	t.Setenv("PITAYA_SERVER_ID", "")
	t.Setenv("PITAYA_SERVER_SERIAL", "serial-7")
	id, err := ResolveServerID("room", 10)
	if err != nil {
		t.Fatal(err)
	}
	if id != "serial-7" {
		t.Fatalf("got %q", id)
	}
}

func TestResolveServerIDFromNodeID(t *testing.T) {
	t.Setenv("PITAYA_SERVER_ID", "")
	t.Setenv("PITAYA_SERVER_SERIAL", "")
	id, err := ResolveServerID("room", 10)
	if err != nil {
		t.Fatal(err)
	}
	if id != "room-10" {
		t.Fatalf("got %q", id)
	}
}

func TestResolveServerIDRejectsWhitespace(t *testing.T) {
	t.Setenv("PITAYA_SERVER_ID", "bad id")
	if _, err := ResolveServerID("room", 1); err == nil {
		t.Fatal("expected whitespace error")
	}
}

func TestApplyServerIDRequireStable(t *testing.T) {
	t.Setenv("PITAYA_REQUIRE_STABLE_SERVER_ID", "1")
	cfg := config.NewDefaultPitayaConfig()
	builder := pitaya.NewDefaultBuilder(false, "room", pitaya.Cluster, map[string]string{}, *cfg)
	if err := ApplyServerID(builder, ""); err == nil {
		t.Fatal("expected require-stable error")
	}
}

func TestApplyServerIDSetsValue(t *testing.T) {
	t.Setenv("PITAYA_REQUIRE_STABLE_SERVER_ID", "0")
	cfg := config.NewDefaultPitayaConfig()
	builder := pitaya.NewDefaultBuilder(false, "room", pitaya.Cluster, map[string]string{}, *cfg)
	if err := ApplyServerID(builder, "room-10"); err != nil {
		t.Fatal(err)
	}
	if builder.Server.ID != "room-10" {
		t.Fatalf("got %q", builder.Server.ID)
	}
}
