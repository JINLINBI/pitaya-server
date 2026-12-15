package inventory

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Repository 背包持久化。
type Repository struct {
	db *gorm.DB
}

// NewRepository 创建仓储。
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// FindStack 按玩家+道具查堆叠。
func (r *Repository) FindStack(ctx context.Context, playerID string, itemID int32) (*Stack, error) {
	return findStack(r.db.WithContext(ctx), playerID, itemID)
}

func findStack(db *gorm.DB, playerID string, itemID int32) (*Stack, error) {
	var s Stack
	err := db.Where("player_id = ? AND item_id = ?", playerID, itemID).First(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// ListByPlayer 列出玩家全部堆叠。
func (r *Repository) ListByPlayer(ctx context.Context, playerID string) ([]Stack, error) {
	var rows []Stack
	err := r.db.WithContext(ctx).
		Where("player_id = ?", playerID).
		Order("item_id asc").
		Find(&rows).Error
	return rows, err
}

// AdjustDelta 原子增减堆叠：delta>0 发放（受 maxStack），delta<0 消耗。
// 发放用 INSERT…ON CONFLICT 做 quantity+=delta（带上限谓词）；消耗用
// conditional UPDATE。不依赖 FOR UPDATE，SQLite / MySQL / Postgres 均适用。
func (r *Repository) AdjustDelta(ctx context.Context, playerID string, itemID, delta, maxStack int32) (int32, error) {
	if delta == 0 {
		return 0, ErrBadQuantity
	}
	db := r.db.WithContext(ctx)
	if delta > 0 {
		return grantAtomic(db, playerID, itemID, delta, maxStack)
	}
	return consumeAtomic(db, playerID, itemID, -delta)
}

func grantAtomic(db *gorm.DB, playerID string, itemID, qty, maxStack int32) (int32, error) {
	if int64(qty) > int64(maxStack) {
		return 0, ErrStackOverflow
	}
	now := time.Now()
	row := Stack{PlayerID: playerID, ItemID: itemID, Quantity: qty, CreatedAt: now, UpdatedAt: now}
	res := db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "player_id"}, {Name: "item_id"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"quantity":   gorm.Expr("quantity + excluded.quantity"),
			"updated_at": now,
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			gorm.Expr("quantity + excluded.quantity <= ?", maxStack),
		}},
	}).Create(&row)
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrStackOverflow
	}
	cur, err := findStack(db, playerID, itemID)
	if err != nil {
		return 0, err
	}
	if cur == nil {
		return 0, ErrStackOverflow
	}
	return cur.Quantity, nil
}

func consumeAtomic(db *gorm.DB, playerID string, itemID, qty int32) (int32, error) {
	res := db.Model(&Stack{}).
		Where("player_id = ? AND item_id = ? AND quantity >= ?", playerID, itemID, qty).
		Updates(map[string]interface{}{
			"quantity":   gorm.Expr("quantity - ?", qty),
			"updated_at": time.Now(),
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrNotEnough
	}
	cur, err := findStack(db, playerID, itemID)
	if err != nil {
		return 0, err
	}
	if cur == nil {
		return 0, nil
	}
	if cur.Quantity <= 0 {
		if err := db.Where("player_id = ? AND item_id = ?", playerID, itemID).Delete(&Stack{}).Error; err != nil {
			return 0, err
		}
		return 0, nil
	}
	return cur.Quantity, nil
}
