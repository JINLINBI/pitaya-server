package roominvite

import (
	"context"
	"errors"
	"strings"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/roominvite"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// InviteReq 邀请已接受好友进入实例房。
type InviteReq struct {
	RoomID string `json:"roomId"`
	UID    string `json:"uid"`
}

// InviteResp 邀请结果；受邀者随后用 roomId 进房。
type InviteResp struct {
	Code     int    `json:"code"`
	ID       uint64 `json:"id"`
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
	Msg      string `json:"msg"`
}

// ListResp 当前玩家收到的邀请。
type ListResp struct {
	Code    int          `json:"code"`
	Invites []InviteView `json:"invites"`
	Msg     string       `json:"msg"`
}

// InviteView 对外视图。
type InviteView struct {
	ID        uint64 `json:"id"`
	RoomID    string `json:"roomId"`
	InviterID string `json:"inviterId"`
}

// AcceptReq 凭邀请确认房间仍在，随后可 room.enter。
type AcceptReq struct {
	RoomID string `json:"roomId"`
}

// AcceptResp 接受邀请后的进房坐标。
type AcceptResp struct {
	Code     int    `json:"code"`
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
	Msg      string `json:"msg"`
}

// InvitePush 推给受邀者。
type InvitePush struct {
	RoomID    string `json:"roomId"`
	ServerID  string `json:"serverId"`
	InviterID string `json:"inviterId"`
}

// Handler 好友邀请 Pitaya 组件（薄适配层）。
type Handler struct {
	component.Base
	invites      *domain.Service
	rooms        RoomGate
	push         Pusher
	frontendType string
}

// New 创建 Handler。
func New(d Deps) *Handler {
	ft := strings.TrimSpace(d.FrontendType)
	if ft == "" {
		ft = "connector"
	}
	return &Handler{invites: d.Invites, rooms: d.Rooms, push: d.Push, frontendType: ft}
}

// Invite 房主或当前成员邀请已接受好友。须会话当前房绑定对准该 roomId。
// 陌生人、pending、非成员、已解绑的 leftover 成员、房间不存在均拒绝。
func (h *Handler) Invite(ctx context.Context, req *InviteReq) (*InviteResp, error) {
	if h.invites == nil {
		return nil, pitaya.Error(errors.New("roominvite unavailable"), "CN-ROOMINVITE", nil)
	}
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &InviteResp{Code: code, Msg: msg}, nil
	}
	uid := s.UID()
	if req == nil {
		return &InviteResp{Code: 400, Msg: "roomId required"}, nil
	}
	roomID := strings.TrimSpace(req.RoomID)
	target := strings.TrimSpace(req.UID)
	if roomID == "" {
		return &InviteResp{Code: 400, Msg: "roomId required"}, nil
	}
	if target == "" {
		return &InviteResp{Code: 400, Msg: "uid required"}, nil
	}

	serverID, owner, found, err := h.lookupRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !found {
		return &InviteResp{Code: 404, Msg: "room not found"}, nil
	}
	// 失败的 Create/Enter 会解开绑定；退组失败时玩家可能仍留在 Group 里，
	// 集群 account 也能从 Sys RPC 会话快照看到该绑定。不得仅凭 leftover 成员或目录房主邀请。
	if sessionInstRoomID(s) != roomID {
		return &InviteResp{Code: 403, Msg: "not room member"}, nil
	}
	// 解绑未能推到 connector 时，快照里残留的旧绑定已被 owner 撤销。
	if gate, ok := h.rooms.(bindRevocationGate); ok {
		revoked, err := gate.BindRevoked(ctx, roomID, uid)
		if err != nil {
			return nil, err
		}
		if revoked {
			return &InviteResp{Code: 403, Msg: "not room member"}, nil
		}
	}
	ok, err := h.canInvite(ctx, roomID, uid, owner)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &InviteResp{Code: 403, Msg: "not room member"}, nil
	}

	inv, err := h.invites.Invite(ctx, uid, target, roomID)
	if err != nil {
		return &InviteResp{Code: mapInviteErr(err), Msg: inviteMsg(err)}, nil
	}
	if h.push != nil {
		_, _ = h.push.SendPushToUsers("onRoomInvite", &InvitePush{
			RoomID: roomID, ServerID: serverID, InviterID: uid,
		}, []string{target}, h.frontendType)
	}
	return &InviteResp{Code: 200, ID: inv.ID, RoomID: roomID, ServerID: serverID, Msg: "ok"}, nil
}

// List 列出当前玩家收到的邀请。
func (h *Handler) List(ctx context.Context) (*ListResp, error) {
	if h.invites == nil {
		return nil, pitaya.Error(errors.New("roominvite unavailable"), "CN-ROOMINVITE", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &ListResp{Code: code, Msg: msg}, nil
	}
	rows, err := h.invites.List(ctx, uid, 50)
	if err != nil {
		return &ListResp{Code: 500, Msg: err.Error()}, nil
	}
	out := make([]InviteView, 0, len(rows))
	for _, r := range rows {
		out = append(out, InviteView{ID: r.ID, RoomID: r.RoomID, InviterID: r.InviterID})
	}
	return &ListResp{Code: 200, Invites: out, Msg: "ok"}, nil
}

// Accept 受邀者凭邀请确认房间仍存在，返回 roomId/serverId，再走原 room.enter。
func (h *Handler) Accept(ctx context.Context, req *AcceptReq) (*AcceptResp, error) {
	if h.invites == nil {
		return nil, pitaya.Error(errors.New("roominvite unavailable"), "CN-ROOMINVITE", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &AcceptResp{Code: code, Msg: msg}, nil
	}
	roomID := ""
	if req != nil {
		roomID = strings.TrimSpace(req.RoomID)
	}
	if roomID == "" {
		return &AcceptResp{Code: 400, Msg: "roomId required"}, nil
	}
	if _, err := h.invites.Accept(ctx, uid, roomID); err != nil {
		return &AcceptResp{Code: mapInviteErr(err), Msg: inviteMsg(err)}, nil
	}
	serverID, _, found, err := h.lookupRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !found {
		return &AcceptResp{Code: 404, Msg: "room not found"}, nil
	}
	return &AcceptResp{Code: 200, RoomID: roomID, ServerID: serverID, Msg: "ok"}, nil
}

func (h *Handler) lookupRoom(ctx context.Context, roomID string) (string, string, bool, error) {
	if h.rooms == nil {
		return "", "", false, errors.New("room gate unavailable")
	}
	return h.rooms.Lookup(ctx, roomID)
}

func sessionInstRoomID(s interface{ Get(string) interface{} }) string {
	if s == nil {
		return ""
	}
	if v := s.Get(room.SessionInstRoomID); v != nil {
		if id, ok := v.(string); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

func (h *Handler) canInvite(ctx context.Context, roomID, uid, owner string) (bool, error) {
	if strings.TrimSpace(owner) != "" && owner == uid {
		return true, nil
	}
	if h.rooms == nil {
		return false, errors.New("room gate unavailable")
	}
	return h.rooms.IsMember(ctx, roomID, uid)
}

func mapInviteErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrNotFriend),
		errors.Is(err, domain.ErrNoInvite):
		return 403
	case errors.Is(err, domain.ErrFriendsNeeded):
		return 500
	default:
		return 400
	}
}

func inviteMsg(err error) string {
	switch {
	case errors.Is(err, domain.ErrNotFriend):
		return "not friends"
	case errors.Is(err, domain.ErrNoInvite):
		return "no invite"
	default:
		return err.Error()
	}
}
