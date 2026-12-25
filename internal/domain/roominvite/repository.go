package roominvite

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// Repository 邀请持久化。
type Repository struct {
	db *gorm.DB
}

// NewRepository 创建仓储。
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// Create 写入一条邀请。
func (r *Repository) Create(ctx context.Context, m *Invite) error {
	return r.db.WithContext(ctx).Create(m).Error
}

// Find 按房间与受邀者查询。
func (r *Repository) Find(ctx context.Context, roomID, inviteeID string) (*Invite, error) {
	var m Invite
	err := r.db.WithContext(ctx).
		Where("room_id = ? AND invitee_id = ?", roomID, inviteeID).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ListByInvitee 列出发给该玩家的邀请。
func (r *Repository) ListByInvitee(ctx context.Context, inviteeID string, limit int) ([]Invite, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []Invite
	err := r.db.WithContext(ctx).
		Where("invitee_id = ?", inviteeID).
		Order("id desc").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}
