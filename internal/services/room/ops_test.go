package room

import (
	"testing"
)

func TestRoomOpsStateIncludesLocator(t *testing.T) {
	r := New(&fakeApp{id: "room-1"}, "connector", nil)
	loc := &EtcdLocator{owned: map[string]string{"r1": "v"}}
	loc.uncertain = map[string]string{"r2": "x"}
	loc.pendingReattach = map[string]struct{}{"r3": {}}
	r.SetLocator(loc)

	st := r.OpsState()
	if st.Locator == nil || st.Locator.OwnedRooms != 1 {
		t.Fatalf("locator ops: %+v", st.Locator)
	}
	if len(st.Locator.UncertainRooms) != 1 || len(st.Locator.PendingReattach) != 1 {
		t.Fatalf("uncertain/reattach: %+v", st.Locator)
	}
	if st.Locator.LeaseTTLSec != 120 || st.Locator.OwnerGoneGraceSec != 240 || st.Locator.CleanupIntervalSec != 40 {
		t.Fatalf("grace/ttl: %+v", st.Locator)
	}
}