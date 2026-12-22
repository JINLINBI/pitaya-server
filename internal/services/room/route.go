package room

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/route"
)

// SessionInstRoomID / SessionInstServerID 前端会话上记录玩家所在实例房（断线退组用）。
const (
	SessionInstRoomID   = "inst_room_id"
	SessionInstServerID = "inst_server_id"
)

// stickyPayload 从请求体解析 serverId / roomId（camelCase）。
type stickyPayload struct {
	ServerID string `json:"serverId"`
	RoomID   string `json:"roomId"`
}

// LookupFunc 按 roomId 解析 owner serverId；未找到时 found=false。
type LookupFunc func(ctx context.Context, roomID string) (serverID string, found bool, err error)

// ExtractServerID 从 JSON payload 取出 serverId；无或非法返回空串。
func ExtractServerID(payload []byte) string {
	return extractSticky(payload).ServerID
}

// ExtractRoomID 从 JSON payload 取出 roomId；无或非法返回空串。
func ExtractRoomID(payload []byte) string {
	return extractSticky(payload).RoomID
}

func extractSticky(payload []byte) stickyPayload {
	if len(payload) == 0 {
		return stickyPayload{}
	}
	var p stickyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return stickyPayload{}
	}
	p.ServerID = strings.TrimSpace(p.ServerID)
	p.RoomID = strings.TrimSpace(p.RoomID)
	return p
}

// SelectRoomServer 选择 room 副本：
// 1. 有 serverId：粘到该副本（保持旧 sticky 路径）；
// 2. 否则有 roomId 且配置了 lookup：按目录粘到 owner；
// 3. 否则随机（大厅 create/join/message）。
func SelectRoomServer(
	ctx context.Context,
	payload []byte,
	servers map[string]*cluster.Server,
	lookup LookupFunc,
) (*cluster.Server, error) {
	p := extractSticky(payload)
	if p.ServerID != "" {
		sv, ok := servers[p.ServerID]
		if !ok {
			return nil, fmt.Errorf("room server %q not in service discovery", p.ServerID)
		}
		return sv, nil
	}
	if p.RoomID != "" && lookup != nil {
		sid, found, err := lookup(ctx, p.RoomID)
		if err != nil {
			return nil, fmt.Errorf("room lookup %q: %w", p.RoomID, err)
		}
		if !found || sid == "" {
			return nil, fmt.Errorf("room %q not found", p.RoomID)
		}
		sv, ok := servers[sid]
		if !ok {
			return nil, fmt.Errorf("room server %q not in service discovery", sid)
		}
		return sv, nil
	}
	for _, sv := range servers {
		return sv, nil
	}
	return nil, fmt.Errorf("no room servers available")
}

// AddStickyRoute 在 frontend 上为 room 类型注册粘性路由。
// loc 可为 nil：此时仅 serverId sticky，无 roomId 查找（单测或不需要查找时）。
// 应在 Build 之后、Start 之前调用。
func AddStickyRoute(app pitaya.Pitaya, loc Locator) error {
	if app == nil {
		return fmt.Errorf("room: nil app")
	}
	var lookup LookupFunc
	if loc != nil {
		lookup = loc.Lookup
	}
	return app.AddRoute("room", func(
		ctx context.Context,
		_ *route.Route,
		payload []byte,
		servers map[string]*cluster.Server,
	) (*cluster.Server, error) {
		return SelectRoomServer(ctx, payload, servers, lookup)
	})
}

// InstanceGroup 实例房间的 Groups 名（etcd 共享成员，广播用；权威仍靠本进程 registry）。
func InstanceGroup(roomID string) string {
	return "inst:" + roomID
}
