package mailbox

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// Repository 邮箱持久化。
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

// Transaction 在同一事务中执行 fn（fn 收到的仓储已绑到该事务）。
func (r *Repository) Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

// Create 写入消息。
func (r *Repository) Create(ctx context.Context, m *Message) error {
	return r.db.WithContext(ctx).Create(m).Error
}

// ListByPlayer 按玩家列出，最新在前。
func (r *Repository) ListByPlayer(ctx context.Context, playerID string, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []Message
	err := r.db.WithContext(ctx).
		Where("player_id = ?", playerID).
		Order("id desc").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

// CountByPlayer 统计玩家邮件数。
func (r *Repository) CountByPlayer(ctx context.Context, playerID string) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Message{}).
		Where("player_id = ?", playerID).
		Count(&n).Error
	return n, err
}

// FindByID 按主键查询。
func (r *Repository) FindByID(ctx context.Context, id uint64) (*Message, error) {
	var m Message
	err := r.db.WithContext(ctx).First(&m, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// MarkRead 标记已读。
func (r *Repository) MarkRead(ctx context.Context, id uint64, playerID string) error {
	res := r.db.WithContext(ctx).
		Model(&Message{}).
		Where("id = ? AND player_id = ?", id, playerID).
		Update("read", true)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimAttachment 原子领取附件：先条件 UPDATE，避免 SELECT 再升级写锁在 SQLite shared-cache 下死锁。
// 成功返回附件道具与数量；并发第二次领取得到 ErrAlreadyClaimed。
func (r *Repository) ClaimAttachment(ctx context.Context, id uint64, playerID string) (itemID, qty int32, err error) {
	db := r.db.WithContext(ctx)
	res := db.Model(&Message{}).
		Where("id = ? AND player_id = ? AND attach_claimed = ? AND attach_item_id > 0 AND attach_qty > 0", id, playerID, false).
		Update("attach_claimed", true)
	if res.Error != nil {
		return 0, 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, 0, classifyClaimMiss(db, id, playerID)
	}
	var m Message
	if err := db.Where("id = ? AND player_id = ?", id, playerID).First(&m).Error; err != nil {
		return 0, 0, err
	}
	return m.AttachItemID, m.AttachQty, nil
}

func classifyClaimMiss(db *gorm.DB, id uint64, playerID string) error {
	var m Message
	err := db.Where("id = ? AND player_id = ?", id, playerID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if m.AttachItemID == 0 || m.AttachQty <= 0 {
		return ErrNoAttachment
	}
	return ErrAlreadyClaimed
}
