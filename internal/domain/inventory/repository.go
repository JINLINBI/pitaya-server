package inventory

import (
	"context"
	"errors"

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

// AdjustDelta 在事务内增减堆叠：delta>0 发放（受 maxStack），delta<0 消耗。
// 用 int64 做加减，避免 int32 溢出；行锁降低并发覆盖。
func (r *Repository) AdjustDelta(ctx context.Context, playerID string, itemID, delta, maxStack int32) (int32, error) {
	var next int32
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cur, err := findStack(tx.Clauses(clause.Locking{Strength: "UPDATE"}), playerID, itemID)
		if err != nil {
			return err
		}
		have := int32(0)
		if cur != nil {
			have = cur.Quantity
		}
		sum := int64(have) + int64(delta)
		if delta > 0 {
			if sum > int64(maxStack) {
				return ErrStackOverflow
			}
		} else if delta < 0 {
			if sum < 0 {
				return ErrNotEnough
			}
		} else {
			return ErrBadQuantity
		}
		next = int32(sum)
		return upsertQuantity(tx, playerID, itemID, next)
	})
	return next, err
}

func upsertQuantity(db *gorm.DB, playerID string, itemID, qty int32) error {
	if qty <= 0 {
		return db.Where("player_id = ? AND item_id = ?", playerID, itemID).Delete(&Stack{}).Error
	}
	s := Stack{PlayerID: playerID, ItemID: itemID, Quantity: qty}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "player_id"}, {Name: "item_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"quantity", "updated_at"}),
	}).Create(&s).Error
}
