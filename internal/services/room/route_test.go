package room

import "testing"

func TestExtractServerID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"invalid json", "{", ""},
		{"no field", `{"roomId":"r1"}`, ""},
		{"present", `{"roomId":"r1","serverId":"room-10"}`, "room-10"},
		{"snake ignored", `{"server_id":"room-10"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractServerID([]byte(tc.in))
			if got != tc.want {
				t.Fatalf("ExtractServerID(%q)=%q want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestInstanceGroup(t *testing.T) {
	t.Parallel()
	if g := InstanceGroup("abc"); g != "inst:abc" {
		t.Fatalf("got %q", g)
	}
}

func TestRegistryOwns(t *testing.T) {
	t.Parallel()
	r := newRegistry()
	if r.has("x") {
		t.Fatal("empty registry should not own x")
	}
	r.put("x")
	if !r.has("x") {
		t.Fatal("expected own x")
	}
	if r.len() != 1 {
		t.Fatalf("len=%d", r.len())
	}
	ids := r.ids()
	if len(ids) != 1 || ids[0] != "x" {
		t.Fatalf("ids=%v", ids)
	}
	r.remove("x")
	if r.has("x") {
		t.Fatal("removed room should not be owned")
	}
}

func TestRegistryTryPutCap(t *testing.T) {
	t.Parallel()
	r := newRegistry()
	if !r.tryPut("a", 1) {
		t.Fatal("first put should succeed")
	}
	if r.tryPut("b", 1) {
		t.Fatal("second put should fail at cap 1")
	}
	if r.len() != 1 {
		t.Fatalf("len=%d", r.len())
	}
}
