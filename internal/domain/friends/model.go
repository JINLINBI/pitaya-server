package friends

import "time"

// Status 好友关系状态。
const (
	StatusPending  = "pending"
	StatusAccepted = "accepted"
)

// Friendship 玩家好友关系（示例领域模型，无 Pitaya 依赖）。
// PlayerID 为发起方；FriendID 为对方。接受后双方可通过 List 看到彼此。
type Friendship struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	PlayerID  string    `gorm:"uniqueIndex:idx_friends_pair;size:64;not null"`
	FriendID  string    `gorm:"uniqueIndex:idx_friends_pair;index;size:64;not null"`
	Status    string    `gorm:"size:16;not null;default:pending"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Friendship) TableName() string { return "friends_friendships" }
