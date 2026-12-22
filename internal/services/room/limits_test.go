package room

import (
	"sync/atomic"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
)

func TestInstanceCapsFromCfgAndDefaults(t *testing.T) {
	r := New(nil, "connector", nil)
	if r.maxInstanceMembers() != defaultMaxInstanceMembers {
		t.Fatalf("default members=%d", r.maxInstanceMembers())
	}
	if r.maxRoomsPerProcess() != defaultMaxRoomsPerProcess {
		t.Fatalf("default rooms=%d", r.maxRoomsPerProcess())
	}

	var ptr atomic.Pointer[gencfg.Tables]
	ptr.Store(&gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{
		MaxInstanceMembers: 3,
		MaxRoomsPerProcess: 5,
	}})
	r = New(nil, "connector", func() *gencfg.Tables { return ptr.Load() })
	if r.maxInstanceMembers() != 3 {
		t.Fatalf("cfg members=%d", r.maxInstanceMembers())
	}
	if r.maxRoomsPerProcess() != 5 {
		t.Fatalf("cfg rooms=%d", r.maxRoomsPerProcess())
	}

	ptr.Store(&gencfg.Tables{TbGlobalConfig: &gencfg.GlobalConfig{
		MaxInstanceMembers: 9,
		MaxRoomsPerProcess: 12,
	}})
	if r.maxInstanceMembers() != 9 || r.maxRoomsPerProcess() != 12 {
		t.Fatalf("reload caps members=%d rooms=%d", r.maxInstanceMembers(), r.maxRoomsPerProcess())
	}
}
