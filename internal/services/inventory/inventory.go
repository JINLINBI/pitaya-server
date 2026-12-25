package inventory

import (
	"context"
	"errors"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// GrantReq 发放道具。
type GrantReq struct {
	ItemID   int32 `json:"item_id"`
	Quantity int32 `json:"quantity"`
}

// GrantResp 发放结果。
type GrantResp struct {
	Code     int    `json:"code"`
	ItemID   int32  `json:"item_id"`
	Quantity int32  `json:"quantity"`
	Msg      string `json:"msg"`
}

// ListResp 背包列表。
type ListResp struct {
	Code   int         `json:"code"`
	Stacks []StackView `json:"stacks"`
	Msg    string      `json:"msg"`
}

// StackView 对外堆叠视图。
type StackView struct {
	ItemID   int32 `json:"item_id"`
	Quantity int32 `json:"quantity"`
}

// ConsumeReq 消耗道具。
type ConsumeReq struct {
	ItemID   int32 `json:"item_id"`
	Quantity int32 `json:"quantity"`
}

// ConsumeResp 消耗结果。
type ConsumeResp struct {
	Code     int    `json:"code"`
	ItemID   int32  `json:"item_id"`
	Quantity int32  `json:"quantity"`
	Msg      string `json:"msg"`
}

// Handler 背包 Pitaya 组件（薄适配层）。
type Handler struct {
	component.Base
	svc              *domain.Service
	allowClientGrant bool
}

// New 创建 Handler。
func New(d Deps) *Handler {
	return &Handler{svc: d.Inventory, allowClientGrant: d.AllowClientGrant}
}

// Grant 向当前玩家发放道具（受 TbItem.max_stack 约束）。
// 仅 AllowClientGrant（非 production）开放；正式发放应由服务端调用 domain，勿对玩家暴露。
func (h *Handler) Grant(ctx context.Context, req *GrantReq) (*GrantResp, error) {
	if h.svc == nil {
		return nil, pitaya.Error(errors.New("inventory unavailable"), "CN-INVENTORY", nil)
	}
	if !h.allowClientGrant {
		return &GrantResp{Code: 403, Msg: "client grant disabled"}, nil
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &GrantResp{Code: code, Msg: msg}, nil
	}
	st, err := h.svc.Grant(ctx, uid, req.ItemID, req.Quantity)
	if err != nil {
		return &GrantResp{Code: mapInvErr(err), Msg: err.Error()}, nil
	}
	return &GrantResp{Code: 200, ItemID: st.ItemID, Quantity: st.Quantity, Msg: "ok"}, nil
}

// List 列出当前玩家背包。
func (h *Handler) List(ctx context.Context) (*ListResp, error) {
	if h.svc == nil {
		return nil, pitaya.Error(errors.New("inventory unavailable"), "CN-INVENTORY", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &ListResp{Code: code, Msg: msg}, nil
	}
	rows, err := h.svc.List(ctx, uid)
	if err != nil {
		return &ListResp{Code: 500, Msg: err.Error()}, nil
	}
	out := make([]StackView, 0, len(rows))
	for _, r := range rows {
		out = append(out, StackView{ItemID: r.ItemID, Quantity: r.Quantity})
	}
	return &ListResp{Code: 200, Stacks: out, Msg: "ok"}, nil
}

// Consume 消耗当前玩家道具。
func (h *Handler) Consume(ctx context.Context, req *ConsumeReq) (*ConsumeResp, error) {
	if h.svc == nil {
		return nil, pitaya.Error(errors.New("inventory unavailable"), "CN-INVENTORY", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &ConsumeResp{Code: code, Msg: msg}, nil
	}
	st, err := h.svc.Consume(ctx, uid, req.ItemID, req.Quantity)
	if err != nil {
		return &ConsumeResp{Code: mapInvErr(err), Msg: err.Error()}, nil
	}
	return &ConsumeResp{Code: 200, ItemID: st.ItemID, Quantity: st.Quantity, Msg: "ok"}, nil
}

func mapInvErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrUnknownItem):
		return 404
	case errors.Is(err, domain.ErrStackOverflow), errors.Is(err, domain.ErrNotEnough),
		errors.Is(err, domain.ErrBadQuantity), errors.Is(err, domain.ErrEmptyPlayer):
		return 400
	default:
		return 500
	}
}
