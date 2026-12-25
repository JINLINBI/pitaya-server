package shop

import "time"

// Wallet 玩家货币余额（按 player_id 唯一）。
type Wallet struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	PlayerID  string    `gorm:"uniqueIndex:idx_shop_wallets_player;size:64;not null"`
	Balance   int32     `gorm:"not null;default:0"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Wallet) TableName() string { return "shop_wallets" }

// StockSold 某 sku 全服已售数量。
type StockSold struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	SKU       string    `gorm:"uniqueIndex:idx_shop_stock_sold_sku;size:64;not null"`
	Sold      int32     `gorm:"not null;default:0"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (StockSold) TableName() string { return "shop_stock_sold" }

// Purchase 玩家对某 sku 的累计购买数量。
type Purchase struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	PlayerID  string    `gorm:"uniqueIndex:idx_shop_player_sku;size:64;not null"`
	SKU       string    `gorm:"uniqueIndex:idx_shop_player_sku;size:64;not null"`
	Quantity  int32     `gorm:"not null;default:0"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Purchase) TableName() string { return "shop_purchases" }
