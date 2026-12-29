package room

import (
	"bytes"
	"context"
	"log"
	"slices"
	"strings"
	"testing"
	"time"
)

type sayProbeApp struct {
	*leftoverApp
	onMembersRead func()
	onSend        func()
}

func (a *sayProbeApp) GroupMembers(ctx context.Context, group string) ([]string, error) {
	members, err := a.leftoverApp.GroupMembers(ctx, group)
	if hook := a.onMembersRead; hook != nil {
		a.onMembersRead = nil
		hook()
	}
	return members, err
}

func (a *sayProbeApp) GroupBroadcast(ctx context.Context, ft, group, route string, v interface{}) error {
	if a.onSend != nil {
		a.onSend()
	}
	return a.leftoverApp.GroupBroadcast(ctx, ft, group, route, v)
}

func (a *sayProbeApp) SendPushToUsers(route string, v interface{}, uids []string, ft string) ([]string, error) {
	if a.onSend != nil {
		a.onSend()
	}
	return a.leftoverApp.SendPushToUsers(route, v, uids, ft)
}

func TestSayBroadcastsWithoutInstMuAndExcludesNewLeftover(t *testing.T) {
	a := &sayProbeApp{leftoverApp: newLeftoverApp()}
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	if err := a.GroupAddMember(context.Background(), InstanceGroup(roomID), bobID); err != nil {
		t.Fatal(err)
	}
	a.take()

	// 读完成员列表后才登记的 leftover 成员也要被排除。
	a.onMembersRead = func() {
		if !r.instMu.TryLock() {
			t.Error("say should read members without instMu")
			return
		}
		r.owned.addLeftover(roomID, bobID)
		r.instMu.Unlock()
	}
	sent := false
	a.onSend = func() {
		sent = true
		if !r.instMu.TryLock() {
			t.Error("say should release instMu before broadcasting")
			return
		}
		r.instMu.Unlock()
	}
	r.Say(aliceCtx, &SayReq{RoomID: roomID, Content: "hi"})
	a.onSend = nil
	got := a.take()
	if !sent || len(got) != 1 || !slices.Equal(got[0].uids, []string{aliceID}) {
		t.Fatalf("say should reach only the bound owner: %+v", got)
	}
}

func TestLeftoverRetryBacksOffAndRotates(t *testing.T) {
	delay := defaultLeftoverRetryInterval
	for i := 0; i < 10; i++ {
		next := nextLeftoverDelay(delay, true)
		if next < delay || next > maxLeftoverRetryInterval {
			t.Fatalf("backoff %v -> %v", delay, next)
		}
		delay = next
	}
	if delay != maxLeftoverRetryInterval {
		t.Fatalf("backoff should reach %v, got %v", maxLeftoverRetryInterval, delay)
	}
	if got := nextLeftoverDelay(delay, false); got != defaultLeftoverRetryInterval {
		t.Fatalf("success should reset delay, got %v", got)
	}

	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	for _, uid := range []string{bobID, carolID, daveID} {
		ctx, _ := boundStub(t, uid)
		makeLeftover(t, a, r, ctx, uid, roomID)
	}
	var tried []string
	a.onRemove = func(_, uid string) { tried = append(tried, uid) }
	a.faults("", true)
	for i := 0; i < 4; i++ {
		if !r.retryLeftovers(context.Background()) {
			t.Fatal("failing sweep should report failure")
		}
	}
	if want := []string{bobID, carolID, daveID, bobID}; !slices.Equal(tried, want) {
		t.Fatalf("each failing sweep should try one member in turn: %v", tried)
	}
	a.faults("", false)
	if r.retryLeftovers(context.Background()) {
		t.Fatal("recovered sweep should succeed")
	}
	if n := len(r.owned.allLeftovers()); n != 0 {
		t.Fatalf("leftovers remain: %d", n)
	}
}

func TestLeftoverRetryRateLimitsLogs(t *testing.T) {
	a := newLeftoverApp()
	r := New(a, "connector", nil)
	aliceCtx, _ := boundStub(t, aliceID)
	roomID := mustCreateRoom(t, r, aliceCtx)
	bobCtx, _ := boundStub(t, bobID)
	makeLeftover(t, a, r, bobCtx, bobID, roomID)

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	a.faults("", true)
	m := leftoverMember{roomID: roomID, uid: bobID}
	for i := 0; i < 3; i++ {
		if err := r.retryLeftover(context.Background(), m); err == nil {
			t.Fatal("retry should fail")
		}
	}
	if n := strings.Count(buf.String(), "retry removing leftover member"); n != 1 {
		t.Fatalf("expected one rate-limited log, got %d", n)
	}
	if !r.owned.allowLeftoverLog(roomID, bobID, time.Now().Add(leftoverLogInterval), leftoverLogInterval) {
		t.Fatal("log should be allowed again after the interval")
	}
}
