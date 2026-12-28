package room

import (
	"context"
	"log"
	"strings"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type groupMemberRemover interface {
	GroupRemoveMember(ctx context.Context, groupName, uid string) error
}

func sessionString(s interface{ Get(string) interface{} }, key string) string {
	if s == nil {
		return ""
	}
	if v := s.Get(key); v != nil {
		if id, ok := v.(string); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// removeFrontendSessionGroups 断线时退出大厅，并按会话当前实例房或未完成退组标记退出 inst 组。
func removeFrontendSessionGroups(app groupMemberRemover, s session.Session) {
	if app == nil || s == nil {
		return
	}
	uid := s.UID()
	if uid == "" {
		return
	}
	leaveGroupOnClose(app, LobbyGroup, uid)
	seen := map[string]struct{}{}
	for _, roomID := range append([]string{sessionString(s, SessionInstRoomID)}, sessionLeavePending(s)...) {
		if roomID == "" {
			continue
		}
		if _, ok := seen[roomID]; ok {
			continue
		}
		seen[roomID] = struct{}{}
		leaveGroupOnClose(app, InstanceGroup(roomID), uid)
	}
}

// leaveGroupOnClose 在会话断开时退组，意外失败只记日志。
// 成员已不在组内或 Group 不存在时视为已退组。
func leaveGroupOnClose(app groupMemberRemover, group, uid string) {
	if err := app.GroupRemoveMember(context.Background(), group, uid); err != nil && !memberGone(err) {
		log.Printf("room: disconnect remove %s from %s failed: %v", uid, group, err)
	}
}

// AttachFrontendLeaveHook 在 frontend SessionPool 上注册退组。
// 集群 room backend 不能使用 session.OnClose（ErrOnCloseBackend），成员清理必须在 connector 完成。
// 同时清理大厅 lobby 与会话上记录的实例房成员；**不**删除空的 inst Group，
// 以便 create 后客户端断开仍保留房间供他人 enter（空房由 owner 进程 Exit / Create 容量回收）。
// 若当前房绑定已解开但退组尚未成功，仍按 SessionInstLeaveRoomID 与 SessionInstLeaveRoomIDs 补退全部待退房间。
// 成功 Create/Enter 后，若玩家已不在补退标记指向的旧房，会清掉该陈旧标记；仍是 leftover 成员时保留，断线继续补退。
// appPtr 在 Build 后赋值；关闭时若尚未 Build 则跳过。
func AttachFrontendLeaveHook(pool session.SessionPool, appPtr *pitaya.Pitaya) {
	if pool == nil || appPtr == nil {
		return
	}
	pool.OnSessionClose(func(s session.Session) {
		if s == nil {
			return
		}
		app := *appPtr
		if app == nil {
			return
		}
		removeFrontendSessionGroups(app, s)
	})
}
