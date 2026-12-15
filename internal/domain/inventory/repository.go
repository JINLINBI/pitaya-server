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
	var s Stack
	err := r.db.WithContext(ctx).
		Where("player_id = ? AND item_id = ?", playerID, itemID).
		First(&s).Error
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

// UpsertQuantity 设置堆叠数量（0 则删除行）。
func (r *Repository) UpsertQuantity(ctx context.Context, playerID string, itemID, qty int32) error {
	if qty <= 0 {
		return r.db.WithContext(ctx).
			Where("player_id = ? AND item_id = ?", playerID, itemID).
			Delete(&Stack{}).Error
	}
	s := Stack{PlayerID: playerID, ItemID: itemID, Quantity: qty}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "player_id"}, {Name: "item_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"quantity", "updated_at"}),
	}).Create(&s).Error
}
