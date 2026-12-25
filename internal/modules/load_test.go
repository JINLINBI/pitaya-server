package modules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeYAML(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pitaya.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadRepoYAMLDefaultsAllOn(t *testing.T) {
	s, err := Load("../../configs/pitaya.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range Catalog() {
		if !s.Enabled(spec.Name) {
			t.Fatalf("repo yaml should keep %s on", spec.Name)
		}
	}
}

func TestLoadMissingFileAllOn(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range Catalog() {
		if !s.Enabled(spec.Name) {
			t.Fatalf("%s should default on", spec.Name)
		}
	}
	if !s.Enabled("account") || !s.Enabled("connector") {
		t.Fatal("account/connector stay on")
	}
}

func TestLoadYAMLOmitsModulesAllOn(t *testing.T) {
	path := writeYAML(t, "pitaya:\n  heartbeat:\n    interval: 7s\n")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Enabled("shop") || !s.Enabled("room") {
		t.Fatal("omitted modules should stay on")
	}
}

func TestLoadYAMLTurnsShopOff(t *testing.T) {
	path := writeYAML(t, "modules:\n  shop: false\n")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Enabled("shop") {
		t.Fatal("shop should be off")
	}
	if !s.Enabled("inventory") || !s.Enabled("mailbox") {
		t.Fatal("unlisted modules stay on")
	}
}

func TestLoadUnknownNameFails(t *testing.T) {
	path := writeYAML(t, "modules:\n  arena: false\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected unknown module error")
	}
	if !strings.Contains(err.Error(), "unknown module arena") {
		t.Fatalf("error: %v", err)
	}
}

func TestLoadAlwaysOnNameFails(t *testing.T) {
	path := writeYAML(t, "modules:\n  account: false\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected always-on name error")
	}
	if !strings.Contains(err.Error(), "unknown module account") {
		t.Fatalf("error: %v", err)
	}
}

func TestLoadDependencyMismatchFails(t *testing.T) {
	path := writeYAML(t, "modules:\n  inventory: false\n  shop: true\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected dependency error")
	}
	if !strings.Contains(err.Error(), "module shop requires inventory") {
		t.Fatalf("error: %v", err)
	}
}

func TestLoadMailboxStaysOnWithoutInventoryOrFriends(t *testing.T) {
	path := writeYAML(t, "modules:\n  inventory: false\n  shop: false\n  mailbox: true\n")
	s, err := Load(path)
	if err != nil {
		t.Fatalf("mailbox on + inventory/shop off should start: %v", err)
	}
	if !s.Enabled("mailbox") || s.Enabled("inventory") || s.Enabled("shop") {
		t.Fatalf("mailbox=%v inventory=%v shop=%v", s.Enabled("mailbox"), s.Enabled("inventory"), s.Enabled("shop"))
	}

	path = writeYAML(t, "modules:\n  friends: false\n  roominvite: false\n  mailbox: true\n")
	s, err = Load(path)
	if err != nil {
		t.Fatalf("mailbox on + friends/roominvite off should start: %v", err)
	}
	if !s.Enabled("mailbox") || s.Enabled("friends") || s.Enabled("roominvite") {
		t.Fatalf("mailbox=%v friends=%v roominvite=%v", s.Enabled("mailbox"), s.Enabled("friends"), s.Enabled("roominvite"))
	}
}

func TestLoadRoominviteStillNeedsFriends(t *testing.T) {
	path := writeYAML(t, "modules:\n  friends: false\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("roominvite on + friends off should fail")
	}
	if !strings.Contains(err.Error(), "module roominvite requires friends") {
		t.Fatalf("error: %v", err)
	}
}

func TestValidateProcessRoomTypeRequiresRoom(t *testing.T) {
	off := AllOn()
	off.enabled["room"] = false
	off.enabled["roominvite"] = false
	off.enabled["party"] = false
	if err := ValidateProcess("room", off); err == nil {
		t.Fatal("--type room with room off should fail")
	} else if !strings.Contains(err.Error(), "--type room requires module room") {
		t.Fatalf("error: %v", err)
	}
	if err := ValidateProcess("account", off); err != nil {
		t.Fatalf("account may run with room off: %v", err)
	}
	if err := ValidateProcess("monolith", off); err != nil {
		t.Fatalf("monolith may run with room off: %v", err)
	}
	if err := ValidateProcess("room", AllOn()); err != nil {
		t.Fatalf("room on: %v", err)
	}
}

func TestLoadPartyNeedsRoom(t *testing.T) {
	path := writeYAML(t, "modules:\n  room: false\n  roominvite: false\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("party on + room off should fail")
	}
	if !strings.Contains(err.Error(), "module party requires room") {
		t.Fatalf("error: %v", err)
	}
}

func TestLoadRoominviteNeedsRoomAndFriends(t *testing.T) {
	path := writeYAML(t, "modules:\n  room: false\n  party: false\n")
	_, err := Load(path)
	if err == nil {
		t.Fatal("roominvite on + room off should fail")
	}
	if !strings.Contains(err.Error(), "module roominvite requires room") {
		t.Fatalf("error: %v", err)
	}
}

func TestLoadCanDisableShopWhenMailboxAndInventoryStayOn(t *testing.T) {
	path := writeYAML(t, "modules:\n  shop: false\n")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Enabled("shop") || !s.Enabled("mailbox") || !s.Enabled("inventory") {
		t.Fatalf("shop off others on: shop=%v mailbox=%v inventory=%v", s.Enabled("shop"), s.Enabled("mailbox"), s.Enabled("inventory"))
	}
}

func TestLoadCanDisableGameplayLeavingPlatform(t *testing.T) {
	var b strings.Builder
	b.WriteString("modules:\n")
	for _, spec := range Catalog() {
		b.WriteString("  ")
		b.WriteString(spec.Name)
		b.WriteString(": false\n")
	}
	path := writeYAML(t, b.String())
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range Catalog() {
		if s.Enabled(spec.Name) {
			t.Fatalf("%s should be off", spec.Name)
		}
	}
	if !s.Enabled("account") || !s.Enabled("connector") {
		t.Fatal("platform stays on")
	}
}

func TestEnvOverridesYAML(t *testing.T) {
	path := writeYAML(t, "modules:\n  shop: false\n")
	t.Setenv("PITAYA_MODULE_SHOP", "1")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Enabled("shop") {
		t.Fatal("env should re-enable shop")
	}
}

func TestEnvUnknownModuleFails(t *testing.T) {
	t.Setenv("PITAYA_MODULE_ARENA", "0")
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatal("expected unknown env module")
	}
	if !strings.Contains(err.Error(), "unknown module PITAYA_MODULE_ARENA") {
		t.Fatalf("error: %v", err)
	}
}

func TestEnvInvalidValueFails(t *testing.T) {
	t.Setenv("PITAYA_MODULE_SHOP", "maybe")
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatal("expected invalid bool")
	}
	if !strings.Contains(err.Error(), "PITAYA_MODULE_SHOP") {
		t.Fatalf("error: %v", err)
	}
}

func TestNilSetDefaultsOn(t *testing.T) {
	var s *Set
	if !s.Enabled("shop") || !s.Enabled("account") {
		t.Fatal("nil set should keep defaults")
	}
	if s.Enabled("not-a-module") {
		t.Fatal("unknown name is not enabled")
	}
}
