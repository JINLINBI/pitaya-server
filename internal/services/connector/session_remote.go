package connector

import (
	"context"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/topfreegames/pitaya/v3/pkg/component"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// SessionRemote 集群 connector 内部 RPC：成功 kick 后清目标会话实例房绑定。
type SessionRemote struct {
	component.Base
	pool session.SessionPool
}

// NewSessionRemote 用本 connector 的 frontend 会话池清绑定。
func NewSessionRemote(pool session.SessionPool) *SessionRemote {
	return &SessionRemote{pool: pool}
}

// ClearInstBind 若本进程持有该 uid 且会话仍绑在 roomId，则清掉 SessionInstRoomID。
// 会话不在本机视为成功，便于 room 向全部 connector 广播。
func (r *SessionRemote) ClearInstBind(_ context.Context, req *sessionpb.ClearInstBindReq) (*sessionpb.ClearInstBindResp, error) {
	if req == nil {
		return &sessionpb.ClearInstBindResp{Code: 400, Msg: "uid and roomId required"}, nil
	}
	uid := strings.TrimSpace(req.GetUid())
	roomID := strings.TrimSpace(req.GetRoomId())
	if uid == "" || roomID == "" {
		return &sessionpb.ClearInstBindResp{Code: 400, Msg: "uid and roomId required"}, nil
	}
	if r == nil || r.pool == nil {
		return &sessionpb.ClearInstBindResp{Code: 503, Msg: "session pool missing"}, nil
	}
	s := r.pool.GetSessionByUID(uid)
	if s == nil {
		return &sessionpb.ClearInstBindResp{Code: 200, Msg: "ok"}, nil
	}
	if err := room.ClearFrontendInstanceBind(s, roomID); err != nil {
		return nil, err
	}
	return &sessionpb.ClearInstBindResp{Code: 200, Msg: "ok"}, nil
}
