package shop

import (
	"context"
	"errors"

	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/shop"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// OfferView 对外目录行。
type OfferView struct {
	SKU      string `json:"sku"`
	ItemID   int32  `json:"item_id"`
	Price    int32  `json:"price"`
	Stock    int32  `json:"stock"`
	BuyLimit int32  `json:"buy_limit"`
	Sold     int32  `json:"sold"`
	Bought   int32  `json:"bought"`
}

// ListResp 商店目录 + 当前余额。
type ListResp struct {
	Code    int         `json:"code"`
	Balance int32       `json:"balance"`
	Offers  []OfferView `json:"offers"`
	Msg     string      `json:"msg"`
}

// BuyReq 购买请求；quantity 缺省为 1。
type BuyReq struct {
	SKU      string `json:"sku"`
	Quantity int32  `json:"quantity"`
}

// BuyResp 购买结果。
type BuyResp struct {
	Code     int    `json:"code"`
	SKU      string `json:"sku"`
	ItemID   int32  `json:"item_id"`
	Quantity int32  `json:"quantity"`
	Paid     int32  `json:"paid"`
	Balance  int32  `json:"balance"`
	StackQty int32  `json:"stack_qty"`
	Msg      string `json:"msg"`
}

// Handler 商店 Pitaya 组件（薄适配层）。
type Handler struct {
	component.Base
	svc *domain.Service
}

// New 创建 Handler。
func New(d Deps) *Handler {
	return &Handler{svc: d.Shop}
}

// List 列出当前 cfg 目录与玩家货币。
func (h *Handler) List(ctx context.Context) (*ListResp, error) {
	if h.svc == nil {
		return nil, pitaya.Error(errors.New("shop unavailable"), "CN-SHOP", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &ListResp{Code: code, Msg: msg}, nil
	}
	cat, err := h.svc.List(ctx, uid)
	if err != nil {
		return &ListResp{Code: mapShopErr(err), Msg: err.Error()}, nil
	}
	out := make([]OfferView, 0, len(cat.Offers))
	for _, o := range cat.Offers {
		out = append(out, OfferView{
			SKU:      o.SKU,
			ItemID:   o.ItemID,
			Price:    o.Price,
			Stock:    o.Stock,
			BuyLimit: o.BuyLimit,
			Sold:     o.Sold,
			Bought:   o.Bought,
		})
	}
	return &ListResp{Code: 200, Balance: cat.Balance, Offers: out, Msg: "ok"}, nil
}

// Buy 扣货币并入账背包（同一事务）。
func (h *Handler) Buy(ctx context.Context, req *BuyReq) (*BuyResp, error) {
	if h.svc == nil {
		return nil, pitaya.Error(errors.New("shop unavailable"), "CN-SHOP", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &BuyResp{Code: code, Msg: msg}, nil
	}
	if req == nil {
		req = &BuyReq{}
	}
	qty := req.Quantity
	if qty == 0 {
		qty = 1
	}
	res, err := h.svc.Buy(ctx, uid, req.SKU, qty)
	if err != nil {
		return &BuyResp{Code: mapShopErr(err), Msg: err.Error()}, nil
	}
	return &BuyResp{
		Code:     200,
		SKU:      res.SKU,
		ItemID:   res.ItemID,
		Quantity: res.Quantity,
		Paid:     res.Paid,
		Balance:  res.Balance,
		StackQty: res.StackQty,
		Msg:      "ok",
	}, nil
}

func mapShopErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrUnknownSKU):
		return 404
	case errors.Is(err, domain.ErrInsufficientCurrency), errors.Is(err, domain.ErrSoldOut),
		errors.Is(err, domain.ErrBuyLimit), errors.Is(err, domain.ErrBadQuantity),
		errors.Is(err, domain.ErrEmptyPlayer), errors.Is(err, domain.ErrEmptySKU),
		errors.Is(err, inventory.ErrStackOverflow), errors.Is(err, inventory.ErrUnknownItem),
		errors.Is(err, inventory.ErrBadQuantity):
		return 400
	default:
		return 500
	}
}
