package roominvite

import (
	"context"
	"errors"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
)

var (
	ErrEmptyPlayer   = errors.New("player_id required")
	ErrEmptyInvitee  = errors.New("invitee required")
	ErrEmptyRoom     = errors.New("room_id required")
	ErrSelfInvite    = errors.New("cannot invite yourself")
	ErrNotFriend     = errors.New("not friends")
	ErrNoInvite      = errors.New("no invite")
	ErrFriendsNeeded = errors.New("friends unavailable")
)

// Service 好友邀请用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo    *Repository
	friends *friends.Service
}

// NewService 创建邀请服务；friends 须注入，邀请仅接受已接受好友。
func NewService(repo *Repository, friends *friends.Service) *Service {
	return &Service{repo: repo, friends: friends}
}

// Invite 记录 inviter 邀请 invitee 进入 roomID。双方须为已接受好友。
// 同一房间对同一受邀者重复邀请返回已有记录。
func (s *Service) Invite(ctx context.Context, inviterID, inviteeID, roomID string) (*Invite, error) {
	inviterID = strings.TrimSpace(inviterID)
	inviteeID = strings.TrimSpace(inviteeID)
	roomID = strings.TrimSpace(roomID)
	if inviterID == "" {
		return nil, ErrEmptyPlayer
	}
	if inviteeID == "" {
		return nil, ErrEmptyInvitee
	}
	if roomID == "" {
		return nil, ErrEmptyRoom
	}
	if inviterID == inviteeID {
		return nil, ErrSelfInvite
	}
	if err := s.ensureFriends(ctx, inviterID, inviteeID); err != nil {
		return nil, err
	}
	if existing, err := s.repo.Find(ctx, roomID, inviteeID); err != nil {
		return nil, err
	} else if existing != nil {
		return existing, nil
	}
	m := &Invite{RoomID: roomID, InviterID: inviterID, InviteeID: inviteeID}
	if err := s.repo.Create(ctx, m); err != nil {
		// 并发下唯一索引可能冲突，再读一次已有行。
		if existing, findErr := s.repo.Find(ctx, roomID, inviteeID); findErr == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}
	return m, nil
}

// Accept 校验 invitee 持有该房邀请，且与邀请人仍为已接受好友。
func (s *Service) Accept(ctx context.Context, inviteeID, roomID string) (*Invite, error) {
	inviteeID = strings.TrimSpace(inviteeID)
	roomID = strings.TrimSpace(roomID)
	if inviteeID == "" {
		return nil, ErrEmptyPlayer
	}
	if roomID == "" {
		return nil, ErrEmptyRoom
	}
	row, err := s.repo.Find(ctx, roomID, inviteeID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrNoInvite
	}
	if err := s.ensureFriends(ctx, row.InviterID, inviteeID); err != nil {
		return nil, err
	}
	return row, nil
}

// List 列出当前玩家收到的邀请。
func (s *Service) List(ctx context.Context, inviteeID string, limit int) ([]Invite, error) {
	inviteeID = strings.TrimSpace(inviteeID)
	if inviteeID == "" {
		return nil, ErrEmptyPlayer
	}
	return s.repo.ListByInvitee(ctx, inviteeID, limit)
}

func (s *Service) ensureFriends(ctx context.Context, a, b string) error {
	if s.friends == nil {
		return ErrFriendsNeeded
	}
	ok, err := s.friends.Accepted(ctx, a, b)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFriend
	}
	return nil
}
