package room

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/golang/protobuf/proto"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

type failingRevocationLocator struct {
	*MemoryLocator
	fail bool
}

func (f *failingRevocationLocator) putRevokedBinds(ctx context.Context, roomID, serverID, owner string, rev bindRevocations) error {
	if f.fail {
		return errors.New("directory write failed")
	}
	return f.MemoryLocator.putRevokedBinds(ctx, roomID, serverID, owner, rev)
}

type localBindRPC struct {
	remote *BindRemote
	err    error
}

func (l localBindRPC) RPCTo(ctx context.Context, serverID, route string, reply, arg proto.Message) error {
	if l.err != nil {
		return l.err
	}
	if serverID != "room-10" || route != BindCheckRoute {
		return errors.New("unexpected route")
	}
	resp, err := l.remote.Check(ctx, arg.(*sessionpb.ClearInstBindReq))
	if err != nil {
		return err
	}
	out := reply.(*sessionpb.ClearInstBindResp)
	out.Code, out.Msg = resp.Code, resp.Msg
	return nil
}

func TestClusterBindCheckSeesUnpersistedRevocation(t *testing.T) {
	app := newFakeApp("room-10")
	loc := &failingRevocationLocator{MemoryLocator: NewMemoryLocator()}
	r := New(app, "connector", nil)
	r.SetLocator(loc)
	roomID := clusterCreate(t, r, newConnectorSession(t, aliceID))
	checker := &clusterOwnerBindChecker{rpc: localBindRPC{remote: NewBindRemote(r)}}
	ctx := context.Background()

	if revoked, err := ClusterBindRevoked(ctx, loc, checker, roomID, aliceID); err != nil || revoked {
		t.Fatalf("bound owner should pass: revoked=%v err=%v", revoked, err)
	}

	loc.fail = true
	bob := newConnectorSession(t, bobID)
	staleLeftover(t, app, r, bob, roomID)
	if revoked, _ := LocatorBindRevoked(ctx, loc, roomID, bobID); revoked {
		t.Fatal("setup should leave the revocation out of the directory")
	}
	if revoked, err := ClusterBindRevoked(ctx, loc, checker, roomID, bobID); err != nil || !revoked {
		t.Fatalf("owner should report the unpersisted revocation: revoked=%v err=%v", revoked, err)
	}

	down := &clusterOwnerBindChecker{rpc: localBindRPC{err: errors.New("rpc down")}}
	if _, err := ClusterBindRevoked(ctx, loc, down, roomID, aliceID); err == nil {
		t.Fatal("unreachable owner should fail the check")
	}
	other := &clusterOwnerBindChecker{rpc: localBindRPC{remote: NewBindRemote(New(newFakeApp("room-10"), "connector", nil))}}
	if _, err := ClusterBindRevoked(ctx, loc, other, roomID, aliceID); err == nil {
		t.Fatal("owner that does not hold the room should fail the check")
	}
}

func TestBindRemoteIsRegistrable(t *testing.T) {
	svc := component.NewService(NewBindRemote(nil), []component.Option{
		component.WithName("bind"),
		component.WithNameFunc(strings.ToLower),
	})
	if err := svc.ExtractRemote(); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.Remotes["check"]; !ok || "room."+svc.Name+".check" != BindCheckRoute {
		t.Fatalf("bind remote not registered as %s: %s %v", BindCheckRoute, svc.Name, svc.Remotes)
	}
}
