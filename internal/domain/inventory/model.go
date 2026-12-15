package inventory

import "time"

// Stack 玩家道具堆叠（按 player_id + item_id 唯一）。
type Stack struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	PlayerID  string    `gorm:"uniqueIndex:idx_inv_player_item;size:64;not null"`
	ItemID    int32     `gorm:"uniqueIndex:idx_inv_player_item;not null"`
	Quantity  int32     `gorm:"not null;default:0"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Stack) TableName() string { return "inventory_stacks" }
