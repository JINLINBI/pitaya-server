package roominvite

import (
	"context"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/roominvite"
)

// RoomGate 查询实例房是否存在、房主与成员。实现不进入 domain。
type RoomGate interface {
	Lookup(ctx context.Context, roomID string) (serverID, owner string, found bool, err error)
	IsMember(ctx context.Context, roomID, uid string) (bool, error)
}

// Pusher 向指定 uid 推送邀请通知。
type Pusher interface {
	SendPushToUsers(route string, v interface{}, uids []string, frontendType string) ([]string, error)
}

// Deps 邀请 Pitaya 组件依赖（不依赖 bootstrap）。
type Deps struct {
	Invites      *domain.Service
	Rooms        RoomGate
	Push         Pusher
	FrontendType string
}
