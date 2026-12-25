package friends

import (
	"context"
	"errors"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
)

var (
	ErrNotFound      = errors.New("friendship not found")
	ErrEmptyPlayer   = errors.New("player_id required")
	ErrEmptyFriend   = errors.New("friend_id required")
	ErrSelfFriend    = errors.New("cannot friend yourself")
	ErrAlreadyExists = errors.New("friendship already exists")
	ErrNotPending    = errors.New("no pending request from that player")
	ErrFriendLimit   = errors.New("friend limit reached")
)

// Service 好友用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo *Repository
	cfg  func() *gencfg.Tables
}

// NewService 创建好友服务；cfg 可为 nil（用内置默认限额）。
func NewService(repo *Repository, cfg func() *gencfg.Tables) *Service {
	return &Service{repo: repo, cfg: cfg}
}

func (s *Service) global() *gencfg.GlobalConfig {
	if s.cfg == nil {
		return nil
	}
	t := s.cfg()
	if t == nil {
		return nil
	}
	return t.TbGlobalConfig
}

func (s *Service) maxFriends() int {
	if g := s.global(); g != nil && g.MaxFriends > 0 {
		return int(g.MaxFriends)
	}
	return 50
}

func (s *Service) listLimit(limit int) int {
	if limit > 0 {
		return limit
	}
	if g := s.global(); g != nil && g.DefaultListLimit > 0 {
		return int(g.DefaultListLimit)
	}
	return 50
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

	n, err := s.repo.CountAccepted(ctx, playerID)
	if err != nil {
		return nil, err
	}
	if int(n) >= s.maxFriends() {
		return nil, ErrFriendLimit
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

	n, err := s.repo.CountAccepted(ctx, playerID)
	if err != nil {
		return err
	}
	if int(n) >= s.maxFriends() {
		return ErrFriendLimit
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

// Accepted 判断双方是否已是接受好友（任一方向；pending 不算）。
func (s *Service) Accepted(ctx context.Context, a, b string) (bool, error) {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" {
		return false, ErrEmptyPlayer
	}
	if b == "" {
		return false, ErrEmptyFriend
	}
	if a == b {
		return false, nil
	}
	row, err := s.repo.FindAcceptedPair(ctx, a, b)
	if err != nil {
		return false, err
	}
	return row != nil, nil
}

// List 列出与当前玩家相关的关系。
func (s *Service) List(ctx context.Context, playerID string, limit int) ([]Friendship, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	return s.repo.ListForPlayer(ctx, playerID, s.listLimit(limit))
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
