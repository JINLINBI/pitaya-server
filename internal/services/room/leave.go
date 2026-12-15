package room

import (
	"context"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// AttachFrontendLeaveHook 在 frontend SessionPool 上注册退组。
// 集群 room backend 不能使用 session.OnClose（ErrOnCloseBackend），成员清理必须在 connector 完成。
// 同时清理大厅 lobby 与会话上记录的实例房成员；**不**删除空的 inst Group，
// 以便 create 后客户端断开仍保留房间供他人 enter（空房由 owner 进程 Exit / Create 容量回收）。
// appPtr 在 Build 后赋值；关闭时若尚未 Build 则跳过。
func AttachFrontendLeaveHook(pool session.SessionPool, appPtr *pitaya.Pitaya) {
	if pool == nil || appPtr == nil {
		return
	}
	pool.OnSessionClose(func(s session.Session) {
		if s == nil {
			return
		}
		uid := s.UID()
		if uid == "" {
			return
		}
		app := *appPtr
		if app == nil {
			return
		}
		ctx := context.Background()
		_ = app.GroupRemoveMember(ctx, LobbyGroup, uid)
		if v := s.Get(SessionInstRoomID); v != nil {
			if roomID, ok := v.(string); ok && roomID != "" {
				_ = app.GroupRemoveMember(ctx, InstanceGroup(roomID), uid)
			}
		}
	})
}
