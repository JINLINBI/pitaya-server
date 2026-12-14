package friends

import (
	"context"
	"errors"
	"strings"
)

var (
	ErrNotFound      = errors.New("friendship not found")
	ErrEmptyPlayer   = errors.New("player_id required")
	ErrEmptyFriend   = errors.New("friend_id required")
	ErrSelfFriend    = errors.New("cannot friend yourself")
	ErrAlreadyExists = errors.New("friendship already exists")
	ErrNotPending    = errors.New("no pending request from that player")
)

// Service 好友用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo *Repository
}

// NewService 创建好友服务。
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

// Request 发起好友申请（pending）。
func (s *Service) Request(ctx context.Context, playerID, friendID string) (*Friendship, error) {
	playerID = strings.TrimSpace(playerID)
	friendID = strings.TrimSpace(friendID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	if friendID == "" {
		return nil, ErrEmptyFriend
	}
	if playerID == friendID {
		return nil, ErrSelfFriend
	}

	// 任一方向已有关系则拒绝重复。
	if existing, err := s.repo.FindPair(ctx, playerID, friendID); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, ErrAlreadyExists
	}
	if reverse, err := s.repo.FindPair(ctx, friendID, playerID); err != nil {
		return nil, err
	} else if reverse != nil {
		return nil, ErrAlreadyExists
	}

	m := &Friendship{PlayerID: playerID, FriendID: friendID, Status: StatusPending}
	if err := s.repo.Create(ctx, m); err != nil {
		return nil, err
	}
	return m, nil
}

// Accept 接受对方发来的 pending 申请。
func (s *Service) Accept(ctx context.Context, playerID, fromPlayerID string) error {
	playerID = strings.TrimSpace(playerID)
	fromPlayerID = strings.TrimSpace(fromPlayerID)
	if playerID == "" {
		return ErrEmptyPlayer
	}
	if fromPlayerID == "" {
		return ErrEmptyFriend
	}

	row, err := s.repo.FindPair(ctx, fromPlayerID, playerID)
	if err != nil {
		return err
	}
	if row == nil {
		return ErrNotFound
	}
	if row.Status != StatusPending {
		return ErrNotPending
	}
	return s.repo.UpdateStatus(ctx, fromPlayerID, playerID, StatusAccepted)
}

// List 列出与当前玩家相关的关系。
func (s *Service) List(ctx context.Context, playerID string, limit int) ([]Friendship, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	return s.repo.ListForPlayer(ctx, playerID, limit)
}

// Remove 解除好友（任一方向）。
func (s *Service) Remove(ctx context.Context, playerID, friendID string) error {
	playerID = strings.TrimSpace(playerID)
	friendID = strings.TrimSpace(friendID)
	if playerID == "" {
		return ErrEmptyPlayer
	}
	if friendID == "" {
		return ErrEmptyFriend
	}
	if playerID == friendID {
		return ErrSelfFriend
	}
	return s.repo.DeletePair(ctx, playerID, friendID)
}
