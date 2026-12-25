package roominvite

import "time"

// Invite 实例房好友邀请（持久化，无 Pitaya 依赖）。
// 房间权威仍在 owner 进程；本表只记录「谁被邀请进哪间房」。
type Invite struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	RoomID    string    `gorm:"uniqueIndex:idx_room_invitee;size:64;not null"`
	InviterID string    `gorm:"size:64;not null"`
	InviteeID string    `gorm:"uniqueIndex:idx_room_invitee;index;size:64;not null"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// TableName GORM 表名。
func (Invite) TableName() string { return "room_invites" }
