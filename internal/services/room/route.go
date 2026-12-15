package room

import (
	"context"
	"encoding/json"
	"fmt"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/route"
)

// SessionInstRoomID / SessionInstServerID 前端会话上记录玩家所在实例房（断线退组用）。
const (
	SessionInstRoomID   = "inst_room_id"
	SessionInstServerID = "inst_server_id"
)

// stickyPayload 从请求体解析 serverId（camelCase）。
type stickyPayload struct {
	ServerID string `json:"serverId"`
	RoomID   string `json:"roomId"`
}

// ExtractServerID 从 JSON payload 取出 serverId；无或非法返回空串。
func ExtractServerID(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	var p stickyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return ""
	}
	return p.ServerID
}

// AddStickyRoute 在 frontend 上为 room 类型注册粘性路由：
// 请求体带 serverId 时打到该副本；否则随机（lobby create/join/message）。
// 应在 Build 之后、Start 之前调用。
func AddStickyRoute(app pitaya.Pitaya) error {
	if app == nil {
		return fmt.Errorf("room: nil app")
	}
	return app.AddRoute("room", func(
		_ context.Context,
		_ *route.Route,
		payload []byte,
		servers map[string]*cluster.Server,
	) (*cluster.Server, error) {
		if sid := ExtractServerID(payload); sid != "" {
			sv, ok := servers[sid]
			if !ok {
				return nil, fmt.Errorf("room server %q not in service discovery", sid)
			}
			return sv, nil
		}
		// 无 serverId：默认随机（与 Pitaya defaultRoute 一致的任意一台）。
		for _, sv := range servers {
			return sv, nil
		}
		return nil, fmt.Errorf("no room servers available")
	})
}

// InstanceGroup 实例房间的 Groups 名（etcd 共享成员，广播用；权威仍靠本进程 registry）。
func InstanceGroup(roomID string) string {
	return "inst:" + roomID
}
