package room

import (
	"context"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// AttachFrontendLeaveHook 在 frontend SessionPool 上注册大厅退组。
// 集群 room backend 不能使用 session.OnClose（ErrOnCloseBackend），成员清理必须在 connector 完成。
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
		_ = app.GroupRemoveMember(context.Background(), LobbyGroup, uid)
	})
}
