package party

import (
	"context"

	"github.com/JINLINBI/pitaya-server/internal/services/room"
)

type locator interface {
	GetOwned(ctx context.Context, roomID string) (serverID, owner string, found bool, err error)
}

// localGate 单体：房间与组队同进程，直接问 Room。
type localGate struct {
	rooms *room.Room
}

// NewLocalGate 用本进程 Room 作为房间门禁。
func NewLocalGate(r *room.Room) RoomGate {
	return &localGate{rooms: r}
}

func (g *localGate) Lookup(ctx context.Context, roomID string) (string, string, bool, error) {
	if g == nil || g.rooms == nil {
		return "", "", false, nil
	}
	return g.rooms.LookupInstance(ctx, roomID)
}

// clusterGate 集群 account：只查 etcd 目录，不连 room 内存。
// 会话当前房绑定由 Enter 根据 connector 转发的会话快照检查；account 不迁会话、不另开权威。
type clusterGate struct {
	owner room.OwnerBindChecker
	loc   locator
}

// NewClusterGate 用 etcd 目录判断房间。
func NewClusterGate(loc locator) RoomGate {
	return &clusterGate{loc: loc}
}

func (g *clusterGate) Lookup(ctx context.Context, roomID string) (string, string, bool, error) {
	if g == nil || g.loc == nil {
		return "", "", false, nil
	}
	return g.loc.GetOwned(ctx, roomID)
}

// bindRevocationGate 查询 owner 是否撤销了该 uid 的实例房会话绑定。
type bindRevocationGate interface {
	BindRevoked(ctx context.Context, roomID, uid string) (bool, error)
}

func (g *localGate) BindRevoked(ctx context.Context, roomID, uid string) (bool, error) {
	if g == nil || g.rooms == nil {
		return false, nil
	}
	return g.rooms.InstanceBindRevoked(ctx, roomID, uid)
}

func (g *clusterGate) BindRevoked(ctx context.Context, roomID, uid string) (bool, error) {
	if g == nil || g.loc == nil {
		return false, nil
	}
	return room.ClusterBindRevoked(ctx, g.loc, g.owner, roomID, uid)
}

// WithOwnerBindCheck 让集群门禁再向实例房 owner 查询撤销记录，覆盖撤销记录未能写入目录的情况。
func WithOwnerBindCheck(g RoomGate, owner room.OwnerBindChecker) RoomGate {
	if c, ok := g.(*clusterGate); ok && c != nil {
		c.owner = owner
	}
	return g
}
