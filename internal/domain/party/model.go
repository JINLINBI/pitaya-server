package party

import "time"

// Party 组队（持久化，无 Pitaya 依赖）。房间绑定只记 roomId，权威仍在 owner 进程。
type Party struct {
	ID        string    `gorm:"primaryKey;size:64"`
	LeaderID  string    `gorm:"size:64;not null;index"`
	RoomID    string    `gorm:"size:64;not null;default:''"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Party) TableName() string { return "parties" }

// Member 队伍成员。player_id 唯一，保证一人一队。
type Member struct {
	PartyID   string    `gorm:"primaryKey;size:64;not null"`
	PlayerID  string    `gorm:"primaryKey;uniqueIndex;size:64;not null"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Member) TableName() string { return "party_members" }

// Invite 队长发出的入队邀请。
type Invite struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	PartyID   string    `gorm:"uniqueIndex:idx_party_invitee;size:64;not null"`
	InviterID string    `gorm:"size:64;not null"`
	InviteeID string    `gorm:"uniqueIndex:idx_party_invitee;index;size:64;not null"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Invite) TableName() string { return "party_invites" }

// View 对外队伍快照。
type View struct {
	ID       string
	LeaderID string
	Members  []string
	RoomID   string
}
