package room

import (
	"context"
	"fmt"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/golang/protobuf/proto"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// BindCheckRoute 是 account 向实例房 owner 查询会话绑定是否已撤销的内部 RPC。
const BindCheckRoute = "room.bind.check"

const (
	bindCheckAllowed = 200
	bindCheckRevoked = 403
)

// BindRemote 集群 room backend 内部 RPC：按 owner 内存中的撤销记录回答。
// 复用 sessionpb 的 uid/roomId 请求与 code/msg 响应。
type BindRemote struct {
	component.Base
	room *Room
}

// NewBindRemote 创建 owner 侧的绑定查询 RPC。
func NewBindRemote(r *Room) *BindRemote {
	return &BindRemote{room: r}
}

// Check 返回 200 表示未撤销，403 表示已撤销。本进程不持有该房时返回 404。
func (b *BindRemote) Check(ctx context.Context, req *sessionpb.ClearInstBindReq) (*sessionpb.ClearInstBindResp, error) {
	uid := strings.TrimSpace(req.GetUid())
	roomID := strings.TrimSpace(req.GetRoomId())
	if uid == "" || roomID == "" {
		return &sessionpb.ClearInstBindResp{Code: 400, Msg: "uid and roomId required"}, nil
	}
	if b == nil || b.room == nil {
		return &sessionpb.ClearInstBindResp{Code: 503, Msg: "room missing"}, nil
	}
	r := b.room
	r.instMu.Lock()
	defer r.instMu.Unlock()
	r.ensureOwned(ctx, roomID)
	if !r.owned.has(roomID) {
		return &sessionpb.ClearInstBindResp{Code: 404, Msg: "room not on this server"}, nil
	}
	if r.owned.isRevoked(roomID, uid) {
		return &sessionpb.ClearInstBindResp{Code: bindCheckRevoked, Msg: "bind revoked"}, nil
	}
	return &sessionpb.ClearInstBindResp{Code: bindCheckAllowed, Msg: "ok"}, nil
}

// OwnerBindChecker 向实例房 owner 查询绑定是否已撤销。
type OwnerBindChecker interface {
	OwnerBindRevoked(ctx context.Context, serverID, roomID, uid string) (bool, error)
}

type rpcTo interface {
	RPCTo(ctx context.Context, serverID, routeStr string, reply, arg proto.Message) error
}

type clusterOwnerBindChecker struct {
	rpc rpcTo
}

// NewClusterOwnerBindChecker 通过内部 RPC 查询 owner 内存中的撤销记录。
func NewClusterOwnerBindChecker(app pitaya.Pitaya) OwnerBindChecker {
	return &clusterOwnerBindChecker{rpc: app}
}

func (c *clusterOwnerBindChecker) OwnerBindRevoked(ctx context.Context, serverID, roomID, uid string) (bool, error) {
	if c == nil || c.rpc == nil || strings.TrimSpace(serverID) == "" {
		return false, fmt.Errorf("room owner bind check unavailable")
	}
	reply := &sessionpb.ClearInstBindResp{}
	if err := c.rpc.RPCTo(ctx, serverID, BindCheckRoute, reply, &sessionpb.ClearInstBindReq{Uid: uid, RoomId: roomID}); err != nil {
		return false, err
	}
	switch reply.GetCode() {
	case bindCheckAllowed:
		return false, nil
	case bindCheckRevoked:
		return true, nil
	default:
		return false, fmt.Errorf("room owner bind check failed: %d %s", reply.GetCode(), reply.GetMsg())
	}
}

// ClusterBindRevoked 先查目录，再问 owner。撤销记录未能写入目录时，owner 内存仍能拦住。
// owner 无法回答时返回错误。
func ClusterBindRevoked(ctx context.Context, loc interface {
	GetOwned(ctx context.Context, roomID string) (serverID, owner string, found bool, err error)
}, owner OwnerBindChecker, roomID, uid string) (bool, error) {
	revoked, err := LocatorBindRevoked(ctx, loc, roomID, uid)
	if err != nil || revoked || owner == nil {
		return revoked, err
	}
	serverID, _, found, err := loc.GetOwned(ctx, roomID)
	if err != nil {
		return false, err
	}
	if !found {
		return true, nil
	}
	return owner.OwnerBindRevoked(ctx, serverID, roomID, uid)
}
