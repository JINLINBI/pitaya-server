package roominvite

import (
	"context"
	"errors"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

type groupChecker interface {
	GroupContainsMember(ctx context.Context, groupName, uid string) (bool, error)
}

type locator interface {
	GetOwned(ctx context.Context, roomID string) (serverID, owner string, found bool, err error)
}

// localGate 单体：房间与邀请同进程，直接问 Room。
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

func (g *localGate) IsMember(ctx context.Context, roomID, uid string) (bool, error) {
	if g == nil || g.rooms == nil {
		return false, nil
	}
	return g.rooms.IsInstanceMember(ctx, roomID, uid)
}

// clusterGate 集群 account：目录查房是否存在，Groups 查成员。
// 会话当前房绑定由 Invite 根据 connector 转发的会话快照检查；account 不迁会话、不另开权威。
type clusterGate struct {
	owner  room.OwnerBindChecker
	groups groupChecker
	loc    locator
}

// NewClusterGate 用 etcd 目录与 Groups 判断房间；account 不连 room 内存。
func NewClusterGate(groups groupChecker, loc locator) RoomGate {
	return &clusterGate{groups: groups, loc: loc}
}

func (g *clusterGate) Lookup(ctx context.Context, roomID string) (string, string, bool, error) {
	if g == nil || g.loc == nil {
		return "", "", false, nil
	}
	return g.loc.GetOwned(ctx, roomID)
}

func (g *clusterGate) IsMember(ctx context.Context, roomID, uid string) (bool, error) {
	if g == nil || g.groups == nil {
		return false, nil
	}
	roomID = strings.TrimSpace(roomID)
	uid = strings.TrimSpace(uid)
	if roomID == "" || uid == "" {
		return false, nil
	}
	in, err := g.groups.GroupContainsMember(ctx, room.InstanceGroup(roomID), uid)
	if err != nil {
		if errors.Is(err, constants.ErrGroupNotFound) {
			return false, nil
		}
		return false, err
	}
	return in, nil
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
