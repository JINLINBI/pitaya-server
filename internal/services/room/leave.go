package room

import (
	"context"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// AttachFrontendLeaveHook 在 frontend SessionPool 上注册退组。
// 集群 room backend 不能使用 session.OnClose（ErrOnCloseBackend），成员清理必须在 connector 完成。
// 同时清理大厅 lobby 与会话上记录的实例房（inst:*）。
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
				group := InstanceGroup(roomID)
				_ = app.GroupRemoveMember(ctx, group, uid)
				// 空房删 etcd Group（本进程 registry 由 owner 侧 Exit/OnClose/create 回收）。
				if n, err := app.GroupCountMembers(ctx, group); err == nil && n == 0 {
					_ = app.GroupDelete(ctx, group)
				}
			}
		}
	})
}
