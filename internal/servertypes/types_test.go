package servertypes

import "testing"

func TestBuiltinNeedDB(t *testing.T) {
	cases := []struct {
		typ  string
		want bool
	}{
		{"monolith", true},
		{"standalone", true},
		{"account", true},
		{"ACCOUNT", true},
		{"connector", false},
		{"room", false},
		{"no-such-type", false},
	}
	for _, c := range cases {
		if got := NeedDB(c.typ); got != c.want {
			t.Fatalf("%s: NeedDB want %v got %v", c.typ, c.want, got)
		}
	}
}

func TestHostsAccounts(t *testing.T) {
	cases := []struct {
		typ  string
		want bool
	}{
		{"monolith", true},
		{"standalone", true},
		{"account", true},
		{" ACCOUNT ", true},
		{"connector", false},
		{"room", false},
		{"quest", false},
		{"", false},
	}
	for _, c := range cases {
		if got := HostsAccounts(c.typ); got != c.want {
			t.Fatalf("%q: HostsAccounts want %v got %v", c.typ, c.want, got)
		}
	}
	for _, b := range ExtraBackends() {
		if HostsAccounts(b.Name) {
			t.Fatalf("extra backend %q should not host accounts", b.Name)
		}
	}
}

func TestKnownAndCluster(t *testing.T) {
	if !Known("monolith") || !Known("connector") || !Known("account") || !Known("room") {
		t.Fatal("builtin types should be known")
	}
	if Known("no-such-type") || Known("") {
		t.Fatal("unknown type should not be known")
	}
	if IsCluster("monolith") || IsCluster("standalone") {
		t.Fatal("monolith should not be cluster")
	}
	if !IsCluster("account") || !IsCluster("connector") || !IsCluster("room") {
		t.Fatal("cluster types")
	}
}

func TestExtraBackendsNeedDBAndReadyzFlag(t *testing.T) {
	for _, b := range ExtraBackends() {
		if !Known(b.Name) {
			t.Fatalf("extra backend %q should be known", b.Name)
		}
		if !IsCluster(b.Name) || IsFrontend(b.Name) || IsBuiltinBackend(b.Name) {
			t.Fatalf("extra backend %q role mismatch", b.Name)
		}
		if got := NeedDB(b.Name); got != b.NeedDB {
			t.Fatalf("%s: NeedDB want %v got %v", b.Name, b.NeedDB, got)
		}
	}
}
