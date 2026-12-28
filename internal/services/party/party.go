package party

import (
	"context"
	"errors"
	"strings"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/party"
	"github.com/JINLINBI/pitaya-server/internal/services/room"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// PartyView 对外队伍。
type PartyView struct {
	PartyID  string   `json:"partyId"`
	LeaderID string   `json:"leaderId"`
	Members  []string `json:"members"`
	RoomID   string   `json:"roomId,omitempty"`
	ServerID string   `json:"serverId,omitempty"`
}

// CreateResp 建队结果。
type CreateResp struct {
	Code int `json:"code"`
	PartyView
	Msg string `json:"msg"`
}

// InviteReq 队长邀请玩家入队。
type InviteReq struct {
	UID string `json:"uid"`
}

// InviteResp 邀请结果；受邀者随后 accept。
type InviteResp struct {
	Code    int    `json:"code"`
	ID      uint64 `json:"id"`
	PartyID string `json:"partyId"`
	Invitee string `json:"inviteeId"`
	Msg     string `json:"msg"`
}

// AcceptReq 凭邀请入队。
type AcceptReq struct {
	PartyID string `json:"partyId"`
}

// AcceptResp 入队后的成员快照。
type AcceptResp struct {
	Code int `json:"code"`
	PartyView
	Msg string `json:"msg"`
}

// GetResp 当前队伍。
type GetResp struct {
	Code int `json:"code"`
	PartyView
	Msg string `json:"msg"`
}

// LeaveResp 离开或解散结果。
type LeaveResp struct {
	Code      int    `json:"code"`
	Disbanded bool   `json:"disbanded"`
	Msg       string `json:"msg"`
}

// EnterReq 队长把队伍绑到已有实例房。
type EnterReq struct {
	RoomID string `json:"roomId"`
}

// EnterResp 全队共用的进房坐标；成员仍走 room.enter。
type EnterResp struct {
	Code     int    `json:"code"`
	PartyID  string `json:"partyId"`
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
	Msg      string `json:"msg"`
}

// InvitePush 推给受邀者。
type InvitePush struct {
	PartyID   string `json:"partyId"`
	InviterID string `json:"inviterId"`
}

// RoomPush 推给其他队员：同一间房的 roomId/serverId。
type RoomPush struct {
	PartyID  string `json:"partyId"`
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// Handler 组队 Pitaya 组件（薄适配层）。
type Handler struct {
	component.Base
	svc          *domain.Service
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
	return &Handler{svc: d.Party, rooms: d.Rooms, push: d.Push, frontendType: ft}
}

func (h *Handler) unavailable() error {
	return pitaya.Error(errors.New("party unavailable"), "CN-PARTY", nil)
}

// Create 创建队伍，调用方为队长。
func (h *Handler) Create(ctx context.Context) (*CreateResp, error) {
	if h.svc == nil {
		return nil, h.unavailable()
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &CreateResp{Code: code, Msg: msg}, nil
	}
	view, err := h.svc.Create(ctx, uid)
	if err != nil {
		return &CreateResp{Code: mapPartyErr(err), Msg: partyMsg(err)}, nil
	}
	return &CreateResp{Code: 200, PartyView: h.viewOf(ctx, view), Msg: "ok"}, nil
}

// Invite 队长邀请尚未入队的玩家。已在其他队伍则拒绝。
func (h *Handler) Invite(ctx context.Context, req *InviteReq) (*InviteResp, error) {
	if h.svc == nil {
		return nil, h.unavailable()
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &InviteResp{Code: code, Msg: msg}, nil
	}
	target := ""
	if req != nil {
		target = strings.TrimSpace(req.UID)
	}
	if target == "" {
		return &InviteResp{Code: 400, Msg: "uid required"}, nil
	}
	inv, err := h.svc.Invite(ctx, uid, target)
	if err != nil {
		return &InviteResp{Code: mapPartyErr(err), Msg: partyMsg(err)}, nil
	}
	if h.push != nil {
		_, _ = h.push.SendPushToUsers("onPartyInvite", &InvitePush{
			PartyID: inv.PartyID, InviterID: uid,
		}, []string{target}, h.frontendType)
	}
	return &InviteResp{Code: 200, ID: inv.ID, PartyID: inv.PartyID, Invitee: target, Msg: "ok"}, nil
}

// Accept 受邀者入队。
func (h *Handler) Accept(ctx context.Context, req *AcceptReq) (*AcceptResp, error) {
	if h.svc == nil {
		return nil, h.unavailable()
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &AcceptResp{Code: code, Msg: msg}, nil
	}
	partyID := ""
	if req != nil {
		partyID = strings.TrimSpace(req.PartyID)
	}
	if partyID == "" {
		return &AcceptResp{Code: 400, Msg: "partyId required"}, nil
	}
	view, err := h.svc.Accept(ctx, uid, partyID)
	if err != nil {
		return &AcceptResp{Code: mapPartyErr(err), Msg: partyMsg(err)}, nil
	}
	return &AcceptResp{Code: 200, PartyView: h.viewOf(ctx, view), Msg: "ok"}, nil
}

// Get 查询当前队伍成员与已绑定房间。
func (h *Handler) Get(ctx context.Context) (*GetResp, error) {
	if h.svc == nil {
		return nil, h.unavailable()
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &GetResp{Code: code, Msg: msg}, nil
	}
	view, err := h.svc.Get(ctx, uid)
	if err != nil {
		return &GetResp{Code: mapPartyErr(err), Msg: partyMsg(err)}, nil
	}
	return &GetResp{Code: 200, PartyView: h.viewOf(ctx, view), Msg: "ok"}, nil
}

// Leave 离开队伍；队长离开则解散。
func (h *Handler) Leave(ctx context.Context) (*LeaveResp, error) {
	if h.svc == nil {
		return nil, h.unavailable()
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &LeaveResp{Code: code, Msg: msg}, nil
	}
	disbanded, err := h.svc.Leave(ctx, uid)
	if err != nil {
		return &LeaveResp{Code: mapPartyErr(err), Msg: partyMsg(err)}, nil
	}
	return &LeaveResp{Code: 200, Disbanded: disbanded, Msg: "ok"}, nil
}

// Enter 队长把队伍放到自己创建的实例房；须会话当前房绑定对准该 roomId，且房主仍在 inst:{roomId} 内。
// 失败的 Create 会解开绑定；目录删除失败时创建者可能仍是目录房主，不得仅凭 owner uid 把队伍绑到该房。
// 集群 account 从 connector 转发的会话快照读取该绑定，不迁会话。
// 队员拿到同一 roomId/serverId 后仍走 room.enter。owner 重启后 uidRoom 不重建，仍绑定且仍在组内的房主可以 party.enter。
func (h *Handler) Enter(ctx context.Context, req *EnterReq) (*EnterResp, error) {
	if h.svc == nil {
		return nil, h.unavailable()
	}
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &EnterResp{Code: code, Msg: msg}, nil
	}
	uid := s.UID()
	roomID := ""
	if req != nil {
		roomID = strings.TrimSpace(req.RoomID)
	}
	if roomID == "" {
		return &EnterResp{Code: 400, Msg: "roomId required"}, nil
	}
	serverID, owner, found, err := h.lookupRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if !found {
		return &EnterResp{Code: 404, Msg: "room not found"}, nil
	}
	if sessionInstRoomID(s) != roomID {
		return &EnterResp{Code: 403, Msg: "not in room"}, nil
	}
	// 解绑未能推到 connector 时，快照里残留的旧绑定已被 owner 撤销。
	if gate, ok := h.rooms.(bindRevocationGate); ok {
		revoked, err := gate.BindRevoked(ctx, roomID, uid)
		if err != nil {
			return nil, err
		}
		if revoked {
			return &EnterResp{Code: 403, Msg: "not in room"}, nil
		}
	}
	if strings.TrimSpace(owner) == "" || owner != uid {
		return &EnterResp{Code: 403, Msg: "not room owner"}, nil
	}
	// 与 room.kick 一致：已退组但会话仍绑定的房主不得绑队。
	inRoom, err := h.rooms.IsMember(ctx, roomID, uid)
	if err != nil {
		return nil, err
	}
	if !inRoom {
		return &EnterResp{Code: 403, Msg: "not in room"}, nil
	}
	view, err := h.svc.BindRoom(ctx, uid, roomID)
	if err != nil {
		return &EnterResp{Code: mapPartyErr(err), Msg: partyMsg(err)}, nil
	}
	if h.push != nil {
		others := make([]string, 0, len(view.Members))
		for _, m := range view.Members {
			if m != uid {
				others = append(others, m)
			}
		}
		if len(others) > 0 {
			_, _ = h.push.SendPushToUsers("onPartyRoom", &RoomPush{
				PartyID: view.ID, RoomID: roomID, ServerID: serverID,
			}, others, h.frontendType)
		}
	}
	return &EnterResp{Code: 200, PartyID: view.ID, RoomID: roomID, ServerID: serverID, Msg: "ok"}, nil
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

func (h *Handler) viewOf(ctx context.Context, view *domain.View) PartyView {
	if view == nil {
		return PartyView{}
	}
	out := PartyView{
		PartyID:  view.ID,
		LeaderID: view.LeaderID,
		Members:  view.Members,
		RoomID:   view.RoomID,
	}
	if strings.TrimSpace(view.RoomID) == "" || h.rooms == nil {
		return out
	}
	serverID, _, found, err := h.rooms.Lookup(ctx, view.RoomID)
	if err == nil && found {
		out.ServerID = serverID
	}
	return out
}

func mapPartyErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrAlreadyInParty),
		errors.Is(err, domain.ErrPartyFull):
		return 409
	case errors.Is(err, domain.ErrNotLeader),
		errors.Is(err, domain.ErrNoInvite):
		return 403
	case errors.Is(err, domain.ErrNotInParty),
		errors.Is(err, domain.ErrPartyGone):
		return 404
	default:
		return 400
	}
}

func partyMsg(err error) string {
	switch {
	case errors.Is(err, domain.ErrAlreadyInParty):
		return "already in a party"
	case errors.Is(err, domain.ErrNotInParty):
		return "not in a party"
	case errors.Is(err, domain.ErrNotLeader):
		return "not party leader"
	case errors.Is(err, domain.ErrPartyFull):
		return "party full"
	case errors.Is(err, domain.ErrNoInvite):
		return "no invite"
	case errors.Is(err, domain.ErrPartyGone):
		return "party not found"
	default:
		return err.Error()
	}
}
