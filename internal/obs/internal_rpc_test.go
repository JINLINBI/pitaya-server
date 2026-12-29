package obs

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestInternalRPCErrorCounter(t *testing.T) {
	before := testutil.ToFloat64(internalRPCErrors.WithLabelValues("checkbind"))
	route := "account.account.checkbind"
	if !isInternalRPCRoute(route) {
		t.Fatal("expected internal route")
	}
	noteInternalRPC(route)
	after := testutil.ToFloat64(internalRPCErrors.WithLabelValues("checkbind"))
	if after != before+1 {
		t.Fatalf("counter: before=%v after=%v", before, after)
	}
	snapBefore := InternalRPCErrorSnapshot()
	noteInternalRPC("account.account.checkbind")
	snapAfter := InternalRPCErrorSnapshot()
	if snapAfter["checkbind"] != snapBefore["checkbind"]+1 {
		t.Fatalf("snap before=%v after=%v", snapBefore, snapAfter)
	}
}