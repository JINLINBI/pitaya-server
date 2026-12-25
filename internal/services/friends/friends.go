package friends

import (
	"context"
	"errors"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// RequestReq 发起好友申请。
type RequestReq struct {
	FriendID string `json:"friend_id"`
}

// RequestResp 申请结果。
type RequestResp struct {
	Code int    `json:"code"`
	ID   uint64 `json:"id"`
	Msg  string `json:"msg"`
}

// AcceptReq 接受好友申请。
type AcceptReq struct {
	FromPlayerID string `json:"from_player_id"`
}

// AcceptResp 接受结果。
type AcceptResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// ListResp 列表。
type ListResp struct {
	Code        int          `json:"code"`
	Friendships []FriendView `json:"friendships"`
	Msg         string       `json:"msg"`
}

// FriendView 对外视图。
type FriendView struct {
	ID       uint64 `json:"id"`
	PlayerID string `json:"player_id"`
	FriendID string `json:"friend_id"`
	Status   string `json:"status"`
}

// RemoveReq 解除好友。
type RemoveReq struct {
	FriendID string `json:"friend_id"`
}

// RemoveResp 解除结果。
type RemoveResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// Handler 好友 Pitaya 组件（薄适配层）。
type Handler struct {
	component.Base
	friends *domain.Service
}

// New 创建 Handler。
func New(d Deps) *Handler {
	return &Handler{friends: d.Friends}
}

// Request 当前玩家向 friend_id 发起申请。
func (h *Handler) Request(ctx context.Context, req *RequestReq) (*RequestResp, error) {
	if h.friends == nil {
		return nil, pitaya.Error(errors.New("friends unavailable"), "CN-FRIENDS", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &RequestResp{Code: code, Msg: msg}, nil
	}
	m, err := h.friends.Request(ctx, uid, req.FriendID)
	if err != nil {
		return mapRequestErr(err), nil
	}
	return &RequestResp{Code: 200, ID: m.ID, Msg: "ok"}, nil
}

// Accept 接受 from_player_id 发来的申请。
func (h *Handler) Accept(ctx context.Context, req *AcceptReq) (*AcceptResp, error) {
	if h.friends == nil {
		return nil, pitaya.Error(errors.New("friends unavailable"), "CN-FRIENDS", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &AcceptResp{Code: code, Msg: msg}, nil
	}
	if err := h.friends.Accept(ctx, uid, req.FromPlayerID); err != nil {
		return mapAcceptErr(err), nil
	}
	return &AcceptResp{Code: 200, Msg: "ok"}, nil
}

// List 列出与当前玩家相关的好友关系。
func (h *Handler) List(ctx context.Context) (*ListResp, error) {
	if h.friends == nil {
		return nil, pitaya.Error(errors.New("friends unavailable"), "CN-FRIENDS", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &ListResp{Code: code, Msg: msg}, nil
	}
	rows, err := h.friends.List(ctx, uid, 50)
	if err != nil {
		return &ListResp{Code: 500, Msg: err.Error()}, nil
	}
	out := make([]FriendView, 0, len(rows))
	for _, r := range rows {
		out = append(out, FriendView{
			ID: r.ID, PlayerID: r.PlayerID, FriendID: r.FriendID, Status: r.Status,
		})
	}
	return &ListResp{Code: 200, Friendships: out, Msg: "ok"}, nil
}

// Remove 解除与 friend_id 的关系。
func (h *Handler) Remove(ctx context.Context, req *RemoveReq) (*RemoveResp, error) {
	if h.friends == nil {
		return nil, pitaya.Error(errors.New("friends unavailable"), "CN-FRIENDS", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &RemoveResp{Code: code, Msg: msg}, nil
	}
	if err := h.friends.Remove(ctx, uid, req.FriendID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return &RemoveResp{Code: 404, Msg: "not found"}, nil
		}
		return &RemoveResp{Code: 400, Msg: err.Error()}, nil
	}
	return &RemoveResp{Code: 200, Msg: "ok"}, nil
}

func mapRequestErr(err error) *RequestResp {
	switch {
	case errors.Is(err, domain.ErrAlreadyExists):
		return &RequestResp{Code: 409, Msg: "already exists"}
	case errors.Is(err, domain.ErrFriendLimit):
		return &RequestResp{Code: 403, Msg: "friend limit reached"}
	case errors.Is(err, domain.ErrSelfFriend),
		errors.Is(err, domain.ErrEmptyFriend),
		errors.Is(err, domain.ErrEmptyPlayer):
		return &RequestResp{Code: 400, Msg: err.Error()}
	default:
		return &RequestResp{Code: 400, Msg: err.Error()}
	}
}

func mapAcceptErr(err error) *AcceptResp {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return &AcceptResp{Code: 404, Msg: "not found"}
	case errors.Is(err, domain.ErrNotPending):
		return &AcceptResp{Code: 400, Msg: "not pending"}
	case errors.Is(err, domain.ErrFriendLimit):
		return &AcceptResp{Code: 403, Msg: "friend limit reached"}
	default:
		return &AcceptResp{Code: 400, Msg: err.Error()}
	}
}
