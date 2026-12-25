package shop

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	soldTable     = "shop_stock_sold"
	purchaseTable = "shop_purchases"
)

// Repository 商店持久化。
type Repository struct {
	db *gorm.DB
}

// NewRepository 创建仓储。
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// WithDB 返回使用同一连接/事务的仓储副本。
func (r *Repository) WithDB(db *gorm.DB) *Repository {
	if r == nil {
		return nil
	}
	if db == nil {
		return r
	}
	return &Repository{db: db}
}

// Transaction 在同一事务中执行 fn。
func (r *Repository) Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

// GetBalance 读取钱包；无记录时 found=false。
func (r *Repository) GetBalance(ctx context.Context, playerID string) (balance int32, found bool, err error) {
	var w Wallet
	err = r.db.WithContext(ctx).Where("player_id = ?", playerID).First(&w).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return w.Balance, true, nil
}

// GetSold 读取全服已售；无记录为 0。
func (r *Repository) GetSold(ctx context.Context, sku string) (int32, error) {
	var row StockSold
	err := r.db.WithContext(ctx).Where("sku = ?", sku).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.Sold, nil
}

// GetBought 读取玩家已购；无记录为 0。
func (r *Repository) GetBought(ctx context.Context, playerID, sku string) (int32, error) {
	var row Purchase
	err := r.db.WithContext(ctx).Where("player_id = ? AND sku = ?", playerID, sku).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.Quantity, nil
}

// EnsureWallet 若无钱包则插入 starting；已有行不改余额。
func (r *Repository) EnsureWallet(ctx context.Context, playerID string, starting int32) error {
	now := time.Now()
	w := Wallet{PlayerID: playerID, Balance: starting, CreatedAt: now, UpdatedAt: now}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "player_id"}},
		DoNothing: true,
	}).Create(&w).Error
}

// Deduct 扣货币；余额不足返回 ErrInsufficientCurrency。成功返回扣后余额。
func (r *Repository) Deduct(ctx context.Context, playerID string, amount int32) (int32, error) {
	if amount <= 0 {
		return 0, ErrBadQuantity
	}
	db := r.db.WithContext(ctx)
	res := db.Model(&Wallet{}).
		Where("player_id = ? AND balance >= ?", playerID, amount).
		Updates(map[string]interface{}{
			"balance":    gorm.Expr("balance - ?", amount),
			"updated_at": time.Now(),
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrInsufficientCurrency
	}
	var w Wallet
	if err := db.Where("player_id = ?", playerID).First(&w).Error; err != nil {
		return 0, err
	}
	return w.Balance, nil
}

// AddSold 原子增加全服已售，受 cfg stock 约束。
func (r *Repository) AddSold(ctx context.Context, sku string, qty, stock int32) error {
	if qty <= 0 {
		return ErrBadQuantity
	}
	if int64(qty) > int64(stock) {
		return ErrSoldOut
	}
	now := time.Now()
	row := StockSold{SKU: sku, Sold: qty, CreatedAt: now, UpdatedAt: now}
	res := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "sku"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"sold":       gorm.Expr(soldTable + ".sold + excluded.sold"),
			"updated_at": now,
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			gorm.Expr(soldTable+".sold + excluded.sold <= ?", stock),
		}},
	}).Create(&row)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrSoldOut
	}
	return nil
}

// AddPurchase 原子增加玩家已购，受限购约束。
func (r *Repository) AddPurchase(ctx context.Context, playerID, sku string, qty, buyLimit int32) error {
	if qty <= 0 {
		return ErrBadQuantity
	}
	if int64(qty) > int64(buyLimit) {
		return ErrBuyLimit
	}
	now := time.Now()
	row := Purchase{PlayerID: playerID, SKU: sku, Quantity: qty, CreatedAt: now, UpdatedAt: now}
	res := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "player_id"}, {Name: "sku"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"quantity":   gorm.Expr(purchaseTable + ".quantity + excluded.quantity"),
			"updated_at": now,
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			gorm.Expr(purchaseTable+".quantity + excluded.quantity <= ?", buyLimit),
		}},
	}).Create(&row)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrBuyLimit
	}
	return nil
}
