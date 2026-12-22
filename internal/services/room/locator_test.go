package room

import (
	"context"
	"testing"
)

func TestMemoryLocatorPutLookupDelete(t *testing.T) {
	t.Parallel()
	loc := NewMemoryLocator()
	ctx := context.Background()

	if _, found, err := loc.Lookup(ctx, "r1"); err != nil || found {
		t.Fatalf("empty lookup found=%v err=%v", found, err)
	}
	if err := loc.Put(ctx, "r1", "room-10"); err != nil {
		t.Fatal(err)
	}
	sid, found, err := loc.Lookup(ctx, "r1")
	if err != nil || !found || sid != "room-10" {
		t.Fatalf("lookup sid=%q found=%v err=%v", sid, found, err)
	}
	if err := loc.Delete(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := loc.Lookup(ctx, "r1"); err != nil || found {
		t.Fatalf("after delete found=%v err=%v", found, err)
	}
}
