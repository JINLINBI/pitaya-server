package shop

import (
	"context"
	"errors"
	"math"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"gorm.io/gorm"
)

var (
	ErrEmptyPlayer          = errors.New("player_id required")
	ErrUnknownSKU           = errors.New("unknown sku")
	ErrBadQuantity          = errors.New("quantity must be > 0")
	ErrInsufficientCurrency = errors.New("insufficient currency")
	ErrSoldOut              = errors.New("sold out")
	ErrBuyLimit             = errors.New("buy limit exceeded")
	ErrInventoryUnavailable = errors.New("inventory unavailable")
	ErrEmptySKU             = errors.New("sku required")
)

// Service 商店用例：列目录、购买（扣货币 + 入背包，同一事务）。
type Service struct {
	repo *Repository
	inv  *inventory.Service
	cfg  func() *gencfg.Tables
}

// NewService 创建服务；cfg 可为 nil（目录为空、起始货币 0）；inv 为 nil 时无法购买。
func NewService(repo *Repository, cfg func() *gencfg.Tables, inv *inventory.Service) *Service {
	return &Service{repo: repo, cfg: cfg, inv: inv}
}

func (s *Service) tables() *gencfg.Tables {
	if s.cfg == nil {
		return nil
	}
	return s.cfg()
}

func (s *Service) global() *gencfg.GlobalConfig {
	t := s.tables()
	if t == nil {
		return nil
	}
	return t.TbGlobalConfig
}

func (s *Service) shopTable() *gencfg.ShopTable {
	t := s.tables()
	if t == nil {
		return nil
	}
	return t.TbShop
}

func (s *Service) offer(sku string) *gencfg.ShopConfig {
	tab := s.shopTable()
	if tab == nil {
		return nil
	}
	return tab.Get(sku)
}

func (s *Service) startingBalance() int32 {
	if g := s.global(); g != nil && g.StartingCurrency > 0 {
		return g.StartingCurrency
	}
	return 0
}

// Offer 目录行 + 已售/已购（库存与限购 = 当前 cfg + 持久化计数）。
type Offer struct {
	SKU      string
	ItemID   int32
	Price    int32
	Stock    int32
	BuyLimit int32
	Sold     int32
	Bought   int32
}

// Catalog 商店列表。
type Catalog struct {
	Balance int32
	Offers  []Offer
}

// BuyResult 购买结果。
type BuyResult struct {
	SKU      string
	ItemID   int32
	Quantity int32
	Paid     int32
	Balance  int32
	StackQty int32
}

// List 返回当前 cfg 目录与玩家余额（无钱包时展示 Luban 起始货币，不落库）。
func (s *Service) List(ctx context.Context, playerID string) (*Catalog, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	bal, found, err := s.repo.GetBalance(ctx, playerID)
	if err != nil {
		return nil, err
	}
	if !found {
		bal = s.startingBalance()
	}
	tab := s.shopTable()
	out := &Catalog{Balance: bal, Offers: []Offer{}}
	if tab == nil {
		return out, nil
	}
	for _, row := range tab.List() {
		if row == nil {
			continue
		}
		sold, err := s.repo.GetSold(ctx, row.SKU)
		if err != nil {
			return nil, err
		}
		bought, err := s.repo.GetBought(ctx, playerID, row.SKU)
		if err != nil {
			return nil, err
		}
		out.Offers = append(out.Offers, Offer{
			SKU:      row.SKU,
			ItemID:   row.ItemID,
			Price:    row.Price,
			Stock:    row.Stock,
			BuyLimit: row.BuyLimit,
			Sold:     sold,
			Bought:   bought,
		})
	}
	return out, nil
}

// Buy 按当前 cfg 扣货币、占库存/限购并入账背包；任一步失败整单回滚。
func (s *Service) Buy(ctx context.Context, playerID, sku string, qty int32) (*BuyResult, error) {
	playerID = strings.TrimSpace(playerID)
	sku = strings.TrimSpace(sku)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	if sku == "" {
		return nil, ErrEmptySKU
	}
	if qty <= 0 {
		return nil, ErrBadQuantity
	}
	if s.inv == nil {
		return nil, ErrInventoryUnavailable
	}
	off := s.offer(sku)
	if off == nil {
		return nil, ErrUnknownSKU
	}
	paid, ok := mul32(off.Price, qty)
	if !ok {
		return nil, ErrInsufficientCurrency
	}
	if int64(qty) > int64(off.Stock) {
		return nil, ErrSoldOut
	}
	if int64(qty) > int64(off.BuyLimit) {
		return nil, ErrBuyLimit
	}

	var out *BuyResult
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		repo := s.repo.WithDB(tx)
		if err := repo.EnsureWallet(ctx, playerID, s.startingBalance()); err != nil {
			return err
		}
		bal, err := repo.Deduct(ctx, playerID, paid)
		if err != nil {
			return err
		}
		if err := repo.AddSold(ctx, sku, qty, off.Stock); err != nil {
			return err
		}
		if err := repo.AddPurchase(ctx, playerID, sku, qty, off.BuyLimit); err != nil {
			return err
		}
		st, err := s.inv.WithDB(tx).Grant(ctx, playerID, off.ItemID, qty)
		if err != nil {
			return err
		}
		out = &BuyResult{
			SKU:      sku,
			ItemID:   off.ItemID,
			Quantity: qty,
			Paid:     paid,
			Balance:  bal,
			StackQty: st.Quantity,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func mul32(a, b int32) (int32, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	p := int64(a) * int64(b)
	if p > math.MaxInt32 {
		return 0, false
	}
	return int32(p), true
}
