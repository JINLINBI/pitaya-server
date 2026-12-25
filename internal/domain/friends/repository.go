package friends

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// Repository 好友关系持久化。
type Repository struct {
	db *gorm.DB
}

// NewRepository 创建仓储。
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// Create 写入一条关系。
func (r *Repository) Create(ctx context.Context, m *Friendship) error {
	return r.db.WithContext(ctx).Create(m).Error
}

// FindPair 按发起方与对方查询。
func (r *Repository) FindPair(ctx context.Context, playerID, friendID string) (*Friendship, error) {
	var m Friendship
	err := r.db.WithContext(ctx).
		Where("player_id = ? AND friend_id = ?", playerID, friendID).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// FindAcceptedPair 查找任一方向上已接受的好友关系。
func (r *Repository) FindAcceptedPair(ctx context.Context, a, b string) (*Friendship, error) {
	var m Friendship
	err := r.db.WithContext(ctx).
		Where("status = ? AND ((player_id = ? AND friend_id = ?) OR (player_id = ? AND friend_id = ?))",
			StatusAccepted, a, b, b, a).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ListForPlayer 列出与玩家相关的关系（我发起的 + 别人发给我的）。
func (r *Repository) ListForPlayer(ctx context.Context, playerID string, limit int) ([]Friendship, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []Friendship
	err := r.db.WithContext(ctx).
		Where("player_id = ? OR friend_id = ?", playerID, playerID).
		Order("id desc").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// CountAccepted 统计玩家已接受好友数（任一方向）。
func (r *Repository) CountAccepted(ctx context.Context, playerID string) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Friendship{}).
		Where("status = ? AND (player_id = ? OR friend_id = ?)", StatusAccepted, playerID, playerID).
		Count(&n).Error
	return n, err
}

// UpdateStatus 更新状态（仅匹配指定发起方→对方）。
func (r *Repository) UpdateStatus(ctx context.Context, playerID, friendID, status string) error {
	res := r.db.WithContext(ctx).
		Model(&Friendship{}).
		Where("player_id = ? AND friend_id = ?", playerID, friendID).
		Update("status", status)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePair 删除任一方向上的配对关系。
func (r *Repository) DeletePair(ctx context.Context, a, b string) error {
	res := r.db.WithContext(ctx).
		Where("(player_id = ? AND friend_id = ?) OR (player_id = ? AND friend_id = ?)", a, b, b, a).
		Delete(&Friendship{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
