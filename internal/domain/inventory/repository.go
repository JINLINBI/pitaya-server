package inventory

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const stackTable = "inventory_stacks"

// Repository 背包持久化。
type Repository struct {
	db *gorm.DB
}

// NewRepository 创建仓储。
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// WithDB 返回使用同一连接/事务的仓储副本（跨域附件扣发）。
func (r *Repository) WithDB(db *gorm.DB) *Repository {
	if r == nil {
		return nil
	}
	if db == nil {
		return r
	}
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
// 发放后显式读回总量（不依赖 RETURNING，兼容 MySQL）；清零删除带 quantity<=0 谓词。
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
	var next int32
	err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		row := Stack{PlayerID: playerID, ItemID: itemID, Quantity: qty, CreatedAt: now, UpdatedAt: now}
		// 表名限定 quantity，避免 Postgres 与 excluded.quantity 歧义。
		res := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "player_id"}, {Name: "item_id"}},
			DoUpdates: clause.Assignments(map[string]interface{}{
				"quantity":   gorm.Expr(stackTable + ".quantity + excluded.quantity"),
				"updated_at": now,
			}),
			Where: clause.Where{Exprs: []clause.Expression{
				gorm.Expr(stackTable+".quantity + excluded.quantity <= ?", maxStack),
			}},
		}).Create(&row)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrStackOverflow
		}
		// 同事务内读回总量；读失败则回滚 upsert，避免“已发放却报错”导致重试双发。
		cur, err := findStack(tx, playerID, itemID)
		if err != nil {
			return err
		}
		if cur == nil {
			return ErrStackOverflow
		}
		next = cur.Quantity
		return nil
	})
	return next, err
}

func consumeAtomic(db *gorm.DB, playerID string, itemID, qty int32) (int32, error) {
	var next int32
	err := db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&Stack{}).
			Where("player_id = ? AND item_id = ? AND quantity >= ?", playerID, itemID, qty).
			Updates(map[string]interface{}{
				"quantity":   gorm.Expr("quantity - ?", qty),
				"updated_at": time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotEnough
		}
		cur, err := findStack(tx, playerID, itemID)
		if err != nil {
			return err
		}
		if cur == nil {
			next = 0
			return nil
		}
		next = cur.Quantity
		if next <= 0 {
			// 仅删 quantity<=0，避免删掉并发 grant 写入的正数堆叠。
			if err := tx.Where("player_id = ? AND item_id = ? AND quantity <= 0", playerID, itemID).
				Delete(&Stack{}).Error; err != nil {
				return err
			}
			next = 0
		}
		return nil
	})
	return next, err
}
