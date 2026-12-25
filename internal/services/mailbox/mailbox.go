package mailbox

import (
	"context"
	"errors"
	"strings"

	invdomain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// SendReq 投递邮件。
// recipient 为空时发给当前玩家（兼容旧客户端）；发给他人须为已接受好友。
// 可选 item_id + quantity：从本人背包扣除并附在信上。
type SendReq struct {
	Recipient string `json:"recipient"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	ItemID    int32  `json:"item_id"`
	Quantity  int32  `json:"quantity"`
}

// SendResp 投递结果。
type SendResp struct {
	Code int    `json:"code"`
	ID   uint64 `json:"id"`
	Msg  string `json:"msg"`
}

// ListResp 列表。
type ListResp struct {
	Code     int       `json:"code"`
	Messages []MsgView `json:"messages"`
	Msg      string    `json:"msg"`
}

// MsgView 对外视图。
type MsgView struct {
	ID       uint64 `json:"id"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Read     bool   `json:"read"`
	ItemID   int32  `json:"item_id"`
	Quantity int32  `json:"quantity"`
	Claimed  bool   `json:"claimed"`
}

// MarkReadReq 标记已读。
type MarkReadReq struct {
	ID uint64 `json:"id"`
}

// MarkReadResp 标记结果。
type MarkReadResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// ClaimReq 领取附件。
type ClaimReq struct {
	ID uint64 `json:"id"`
}

// ClaimResp 领取结果。
type ClaimResp struct {
	Code     int    `json:"code"`
	ItemID   int32  `json:"item_id"`
	Quantity int32  `json:"quantity"`
	Msg      string `json:"msg"`
}

// Handler 邮箱 Pitaya 组件（薄适配层）。
type Handler struct {
	component.Base
	mailbox *domain.Service
}

// New 创建 Handler。
func New(d Deps) *Handler {
	return &Handler{mailbox: d.Mailbox}
}

// Send 投递邮件。发件人始终为当前会话 UID；recipient 为空则发给自己。
func (h *Handler) Send(ctx context.Context, req *SendReq) (*SendResp, error) {
	if h.mailbox == nil {
		return nil, pitaya.Error(errors.New("mailbox unavailable"), "CN-MAILBOX", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &SendResp{Code: code, Msg: msg}, nil
	}
	recipient := strings.TrimSpace(req.Recipient)
	if recipient == "" {
		recipient = uid
	}
	m, err := h.mailbox.SendFromPlayer(ctx, domain.SendInput{
		PlayerID: recipient,
		SenderID: uid,
		Title:    req.Title,
		Body:     req.Body,
		ItemID:   req.ItemID,
		Quantity: req.Quantity,
	})
	if err != nil {
		return &SendResp{Code: mapSendErr(err), Msg: sendMsg(err)}, nil
	}
	return &SendResp{Code: 200, ID: m.ID, Msg: "ok"}, nil
}

// List 列出当前玩家邮箱。
func (h *Handler) List(ctx context.Context) (*ListResp, error) {
	if h.mailbox == nil {
		return nil, pitaya.Error(errors.New("mailbox unavailable"), "CN-MAILBOX", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &ListResp{Code: code, Msg: msg}, nil
	}
	rows, err := h.mailbox.List(ctx, uid, 50)
	if err != nil {
		return &ListResp{Code: 500, Msg: err.Error()}, nil
	}
	out := make([]MsgView, 0, len(rows))
	for _, r := range rows {
		out = append(out, MsgView{
			ID: r.ID, Title: r.Title, Body: r.Body, Read: r.Read,
			ItemID: r.AttachItemID, Quantity: r.AttachQty, Claimed: r.AttachClaimed,
		})
	}
	return &ListResp{Code: 200, Messages: out, Msg: "ok"}, nil
}

// MarkRead 标记已读。
func (h *Handler) MarkRead(ctx context.Context, req *MarkReadReq) (*MarkReadResp, error) {
	if h.mailbox == nil {
		return nil, pitaya.Error(errors.New("mailbox unavailable"), "CN-MAILBOX", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &MarkReadResp{Code: code, Msg: msg}, nil
	}
	if err := h.mailbox.MarkRead(ctx, uid, req.ID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return &MarkReadResp{Code: 404, Msg: "not found"}, nil
		}
		return &MarkReadResp{Code: 400, Msg: err.Error()}, nil
	}
	return &MarkReadResp{Code: 200, Msg: "ok"}, nil
}

// Claim 领取当前玩家邮件上的附件，入账本人背包。
func (h *Handler) Claim(ctx context.Context, req *ClaimReq) (*ClaimResp, error) {
	if h.mailbox == nil {
		return nil, pitaya.Error(errors.New("mailbox unavailable"), "CN-MAILBOX", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &ClaimResp{Code: code, Msg: msg}, nil
	}
	got, err := h.mailbox.Claim(ctx, uid, req.ID)
	if err != nil {
		return &ClaimResp{Code: mapClaimErr(err), Msg: claimMsg(err)}, nil
	}
	return &ClaimResp{Code: 200, ItemID: got.ItemID, Quantity: got.Quantity, Msg: "ok"}, nil
}

func mapSendErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrMailboxFull),
		errors.Is(err, domain.ErrNotFriend),
		errors.Is(err, domain.ErrFriendsUnavailable):
		return 403
	case errors.Is(err, invdomain.ErrUnknownItem):
		return 404
	case errors.Is(err, domain.ErrInventoryUnavailable):
		return 500
	default:
		return 400
	}
}

func sendMsg(err error) string {
	switch {
	case errors.Is(err, domain.ErrMailboxFull):
		return "mailbox full"
	case errors.Is(err, domain.ErrNotFriend):
		return "not friends"
	case errors.Is(err, domain.ErrFriendsUnavailable):
		return "friends unavailable"
	default:
		return err.Error()
	}
}

func mapClaimErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return 404
	case errors.Is(err, domain.ErrAlreadyClaimed):
		return 409
	case errors.Is(err, domain.ErrNoAttachment),
		errors.Is(err, invdomain.ErrStackOverflow),
		errors.Is(err, invdomain.ErrBadQuantity),
		errors.Is(err, invdomain.ErrUnknownItem):
		return 400
	case errors.Is(err, domain.ErrInventoryUnavailable):
		return 500
	default:
		return 400
	}
}

func claimMsg(err error) string {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return "not found"
	case errors.Is(err, domain.ErrNoAttachment):
		return "no attachment"
	case errors.Is(err, domain.ErrAlreadyClaimed):
		return "already claimed"
	default:
		return err.Error()
	}
}
