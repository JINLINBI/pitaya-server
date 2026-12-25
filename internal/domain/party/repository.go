package party

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// Repository 组队持久化。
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

// Transaction 在同一事务中执行 fn。
func (r *Repository) Transaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

// CreateParty 写入队伍。
func (r *Repository) CreateParty(ctx context.Context, p *Party) error {
	return r.db.WithContext(ctx).Create(p).Error
}

// FindParty 按 id 查询；没有则 nil。
func (r *Repository) FindParty(ctx context.Context, partyID string) (*Party, error) {
	var p Party
	err := r.db.WithContext(ctx).Where("id = ?", partyID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// SetRoomID 写入队伍绑定的实例房。
func (r *Repository) SetRoomID(ctx context.Context, partyID, roomID string) error {
	return r.db.WithContext(ctx).Model(&Party{}).Where("id = ?", partyID).Update("room_id", roomID).Error
}

// DeleteParty 删除队伍行。
func (r *Repository) DeleteParty(ctx context.Context, partyID string) error {
	return r.db.WithContext(ctx).Where("id = ?", partyID).Delete(&Party{}).Error
}

// AddMember 写入成员。player_id 唯一冲突时返回 error。
func (r *Repository) AddMember(ctx context.Context, m *Member) error {
	return r.db.WithContext(ctx).Create(m).Error
}

// FindMemberByPlayer 按玩家查所属队伍成员行。
func (r *Repository) FindMemberByPlayer(ctx context.Context, playerID string) (*Member, error) {
	var m Member
	err := r.db.WithContext(ctx).Where("player_id = ?", playerID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ListMembers 按入队顺序返回成员 uid。
func (r *Repository) ListMembers(ctx context.Context, partyID string) ([]Member, error) {
	var rows []Member
	err := r.db.WithContext(ctx).
		Where("party_id = ?", partyID).
		Order("created_at asc, player_id asc").
		Find(&rows).Error
	return rows, err
}

// CountMembers 队伍人数。
func (r *Repository) CountMembers(ctx context.Context, partyID string) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Member{}).Where("party_id = ?", partyID).Count(&n).Error
	return n, err
}

// DeleteMember 移除一名成员。
func (r *Repository) DeleteMember(ctx context.Context, partyID, playerID string) error {
	return r.db.WithContext(ctx).
		Where("party_id = ? AND player_id = ?", partyID, playerID).
		Delete(&Member{}).Error
}

// DeleteMembers 移除队伍全部成员。
func (r *Repository) DeleteMembers(ctx context.Context, partyID string) error {
	return r.db.WithContext(ctx).Where("party_id = ?", partyID).Delete(&Member{}).Error
}

// CreateInvite 写入邀请。
func (r *Repository) CreateInvite(ctx context.Context, inv *Invite) error {
	return r.db.WithContext(ctx).Create(inv).Error
}

// FindInvite 按队伍与受邀者查询。
func (r *Repository) FindInvite(ctx context.Context, partyID, inviteeID string) (*Invite, error) {
	var inv Invite
	err := r.db.WithContext(ctx).
		Where("party_id = ? AND invitee_id = ?", partyID, inviteeID).
		First(&inv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &inv, nil
}

// DeleteInvitesForParty 清掉该队全部邀请。
func (r *Repository) DeleteInvitesForParty(ctx context.Context, partyID string) error {
	return r.db.WithContext(ctx).Where("party_id = ?", partyID).Delete(&Invite{}).Error
}

// DeleteInvitesForInvitee 清掉发给该玩家的全部邀请。
func (r *Repository) DeleteInvitesForInvitee(ctx context.Context, inviteeID string) error {
	return r.db.WithContext(ctx).Where("invitee_id = ?", inviteeID).Delete(&Invite{}).Error
}
