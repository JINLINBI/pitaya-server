package room

import (
	"context"
	"testing"

	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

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

func TestExtractRoomID(t *testing.T) {
	t.Parallel()
	if got := ExtractRoomID([]byte(`{"roomId":"r1"}`)); got != "r1" {
		t.Fatalf("got %q", got)
	}
	if got := ExtractRoomID([]byte(`{"serverId":"room-10"}`)); got != "" {
		t.Fatalf("got %q", got)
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
	r.put("x", "owner-1")
	if !r.has("x") {
		t.Fatal("expected own x")
	}
	if r.owner("x") != "owner-1" {
		t.Fatalf("owner=%q", r.owner("x"))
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
	if !r.tryPut("a", "o", 1) {
		t.Fatal("first put should succeed")
	}
	if r.tryPut("b", "o", 1) {
		t.Fatal("second put should fail at cap 1")
	}
	if r.len() != 1 {
		t.Fatalf("len=%d", r.len())
	}
}

func TestSelectRoomServerStickyAndLookup(t *testing.T) {
	t.Parallel()
	servers := map[string]*cluster.Server{
		"room-10": {ID: "room-10"},
		"room-11": {ID: "room-11"},
	}
	loc := NewMemoryLocator()
	if err := loc.Put(context.Background(), "rid-1", "room-11"); err != nil {
		t.Fatal(err)
	}

	// 带冲突 serverId：拒绝，不得改写到 payload 指定的副本。
	if _, err := SelectRoomServer(context.Background(), []byte(`{"roomId":"rid-1","serverId":"room-10"}`), servers, loc.Lookup); err == nil {
		t.Fatal("disagreeing sticky serverId should be rejected")
	}

	// 只带 roomId：按目录查找。
	sv, err := SelectRoomServer(context.Background(), []byte(`{"roomId":"rid-1"}`), servers, loc.Lookup)
	if err != nil || sv.ID != "room-11" {
		t.Fatalf("lookup by roomId: sv=%v err=%v", sv, err)
	}

	// 与目录一致的 serverId 仍粘到 owner。
	sv, err = SelectRoomServer(context.Background(), []byte(`{"roomId":"rid-1","serverId":"room-11"}`), servers, loc.Lookup)
	if err != nil || sv.ID != "room-11" {
		t.Fatalf("matching sticky serverId: sv=%v err=%v", sv, err)
	}

	if _, err := SelectRoomServer(context.Background(), []byte(`{"roomId":"missing"}`), servers, loc.Lookup); err == nil {
		t.Fatal("missing room should fail lookup route")
	}

	if _, err := SelectRoomServer(context.Background(), []byte(`{"roomId":"missing","serverId":"room-10"}`), servers, loc.Lookup); err == nil {
		t.Fatal("missing directory must fail even with sticky serverId")
	}

	sv, err = SelectRoomServer(context.Background(), []byte(`{}`), servers, loc.Lookup)
	if err != nil || sv == nil {
		t.Fatalf("lobby random: sv=%v err=%v", sv, err)
	}

	sv, err = SelectRoomServerForRoute(context.Background(), "join", []byte(`{}`), servers, loc.Lookup)
	if err != nil || sv == nil {
		t.Fatalf("lobby join without room: sv=%v err=%v", sv, err)
	}
}

func sessionRoomCtx(roomID string) context.Context {
	s := &stubSession{uid: "alice", data: map[string]interface{}{}}
	if roomID != "" {
		s.data[SessionInstRoomID] = roomID
	}
	return context.WithValue(context.Background(), constants.SessionCtxKey, s)
}

func TestSelectRoomServerExitKickWithoutPayloadRoomID(t *testing.T) {
	t.Parallel()
	servers := map[string]*cluster.Server{
		"room-10": {ID: "room-10"},
		"room-11": {ID: "room-11"},
	}
	loc := NewMemoryLocator()
	if err := loc.Put(context.Background(), "rid-1", "room-11"); err != nil {
		t.Fatal(err)
	}
	ctx := sessionRoomCtx("rid-1")

	for _, method := range []string{"exit", "kick"} {
		t.Run(method, func(t *testing.T) {
			sv, err := SelectRoomServerForRoute(ctx, method, []byte(`{}`), servers, loc.Lookup)
			if err != nil || sv == nil || sv.ID != "room-11" {
				t.Fatalf("session room should route to directory owner: sv=%v err=%v", sv, err)
			}

			sv, err = SelectRoomServerForRoute(ctx, method, []byte(`{"serverId":"room-11"}`), servers, loc.Lookup)
			if err != nil || sv == nil || sv.ID != "room-11" {
				t.Fatalf("matching serverId should still route: sv=%v err=%v", sv, err)
			}

			if _, err := SelectRoomServerForRoute(ctx, method, []byte(`{"serverId":"room-10"}`), servers, loc.Lookup); err == nil {
				t.Fatal("disagreeing serverId should be rejected")
			}

			missCtx := sessionRoomCtx("missing")
			if _, err := SelectRoomServerForRoute(missCtx, method, []byte(`{"serverId":"room-10"}`), servers, loc.Lookup); err == nil {
				t.Fatal("missing directory must fail even with sticky serverId")
			}

			emptyCtx := sessionRoomCtx("")
			if _, err := SelectRoomServerForRoute(emptyCtx, method, []byte(`{"serverId":"room-10"}`), servers, loc.Lookup); err == nil {
				t.Fatal("no session room must fail even with sticky serverId")
			}

			if _, err := SelectRoomServerForRoute(context.Background(), method, []byte(`{"serverId":"room-10"}`), servers, loc.Lookup); err == nil {
				t.Fatal("missing session must fail even with sticky serverId")
			}

			sv, err = SelectRoomServerForRoute(ctx, method, []byte(`{"roomId":"rid-1"}`), servers, loc.Lookup)
			if err != nil || sv == nil || sv.ID != "room-11" {
				t.Fatalf("payload roomId keeps directory rule: sv=%v err=%v", sv, err)
			}
		})
	}
}
