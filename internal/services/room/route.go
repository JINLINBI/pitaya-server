package room

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/route"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// SessionInstRoomID / SessionInstServerID 前端会话上记录玩家所在实例房（断线退组用）。
// SessionInstLeaveRoomID 在解开当前房绑定但退组尚未成功时留给断线钩子补退，只存一间房。
// SessionInstLeaveRoomIDs 存其余待补退的房间。
const (
	SessionInstRoomID       = "inst_room_id"
	SessionInstServerID     = "inst_server_id"
	SessionInstLeaveRoomID  = "inst_leave_room_id"
	SessionInstLeaveRoomIDs = "inst_leave_room_ids"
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

// SelectRoomServer 选择 room 副本（不区分方法）。
// payload 已带 roomId 时按目录解析；无 roomId 时走大厅路径。
// exit/kick 省略 roomId 须走 SelectRoomServerForRoute，以便用会话实例房查目录。
func SelectRoomServer(
	ctx context.Context,
	payload []byte,
	servers map[string]*cluster.Server,
	lookup LookupFunc,
) (*cluster.Server, error) {
	return SelectRoomServerForRoute(ctx, "", payload, servers, lookup)
}

// SelectRoomServerForRoute 按方法选择 room 副本：
//  1. payload 有 roomId：必须查目录得到当前 owner；目录缺失或过期立刻失败，不得回退到 payload serverId。
//     客户端 serverId 若与目录 owner 不一致则拒绝，不改写 payload。
//  2. exit/kick 省略 roomId：用 frontend 会话上的实例房 roomId 查目录，规则同 1。
//     会话无实例房、或目录缺失/过期，立刻失败，不得回退 sticky serverId。
//  3. 大厅等其它方法（create/join/message）：无 roomId 但有 serverId 时发往该副本，副本不在服务发现中则失败；
//     两者都没有时取 servers map 遍历到的第一个副本。map 遍历起点不固定，但不保证均匀分布。
func SelectRoomServerForRoute(
	ctx context.Context,
	method string,
	payload []byte,
	servers map[string]*cluster.Server,
	lookup LookupFunc,
) (*cluster.Server, error) {
	p := extractSticky(payload)
	roomID := p.RoomID
	if roomID == "" && sessionInstanceRoute(method) {
		roomID = sessionInstRoomIDFromCtx(ctx)
		if roomID == "" {
			return nil, fmt.Errorf("roomId required")
		}
	}
	if roomID != "" {
		return selectDirectoryOwner(ctx, roomID, p.ServerID, servers, lookup)
	}
	if p.ServerID != "" {
		sv, ok := servers[p.ServerID]
		if !ok {
			return nil, fmt.Errorf("room server %q not in service discovery", p.ServerID)
		}
		return sv, nil
	}
	for _, sv := range servers {
		return sv, nil
	}
	return nil, fmt.Errorf("no room servers available")
}

func selectDirectoryOwner(
	ctx context.Context,
	roomID, clientServerID string,
	servers map[string]*cluster.Server,
	lookup LookupFunc,
) (*cluster.Server, error) {
	if lookup == nil {
		return nil, fmt.Errorf("room %q not found", roomID)
	}
	sid, found, err := lookup(ctx, roomID)
	if err != nil {
		return nil, fmt.Errorf("room lookup %q: %w", roomID, err)
	}
	if !found || sid == "" {
		return nil, fmt.Errorf("room %q not found", roomID)
	}
	if clientServerID != "" && clientServerID != sid {
		return nil, fmt.Errorf("room %q serverId %q does not match directory owner %q", roomID, clientServerID, sid)
	}
	sv, ok := servers[sid]
	if !ok {
		return nil, fmt.Errorf("room server %q not in service discovery", sid)
	}
	return sv, nil
}

func sessionInstanceRoute(method string) bool {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "exit", "kick":
		return true
	default:
		return false
	}
}

func sessionInstRoomIDFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	s, _ := ctx.Value(constants.SessionCtxKey).(session.Session)
	if s == nil {
		return ""
	}
	return sessionInstRoomID(s)
}

// AddStickyRoute 在 frontend 上为 room 类型注册粘性路由。
// 有 roomId 或 exit/kick 会话实例房时必须能查目录；loc 为 nil 时这些请求立刻失败。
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
		rt *route.Route,
		payload []byte,
		servers map[string]*cluster.Server,
	) (*cluster.Server, error) {
		method := ""
		if rt != nil {
			method = rt.Method
		}
		return SelectRoomServerForRoute(ctx, method, payload, servers, lookup)
	})
}

// InstanceGroup 实例房间的 Groups 名（etcd 共享成员，广播用；权威仍靠本进程 registry）。
func InstanceGroup(roomID string) string {
	return "inst:" + roomID
}
