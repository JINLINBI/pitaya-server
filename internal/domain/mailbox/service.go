package mailbox

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
)

var (
	ErrNotFound     = errors.New("message not found")
	ErrEmptyPlayer  = errors.New("player_id required")
	ErrInvalidTitle = errors.New("title required (length out of range)")
	ErrInvalidBody  = errors.New("body required (length out of range)")
	ErrMailboxFull  = errors.New("mailbox full")
)

// Service 邮箱用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo *Repository
	cfg  func() *gencfg.Tables
}

// NewService 创建邮箱服务；cfg 可为 nil（用内置默认限额）。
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

func (s *Service) titleBounds() (min, max int) {
	min = 1
	max = 64
	if g := s.global(); g != nil && g.MaxMailboxTitleLen > 0 {
		max = int(g.MaxMailboxTitleLen)
	}
	return min, max
}

func (s *Service) bodyBounds() (min, max int) {
	min = 1
	max = 1024
	if g := s.global(); g != nil && g.MaxMailboxBodyLen > 0 {
		max = int(g.MaxMailboxBodyLen)
	}
	return min, max
}

func (s *Service) maxMessages() int {
	if g := s.global(); g != nil && g.MaxMailboxMessages > 0 {
		return int(g.MaxMailboxMessages)
	}
	return 100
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

// SendInput 发送入参。
type SendInput struct {
	PlayerID string
	Title    string
	Body     string
}

// Send 向玩家邮箱投递一条消息（示例：可由系统或其它玩法调用）。
func (s *Service) Send(ctx context.Context, in SendInput) (*Message, error) {
	playerID := strings.TrimSpace(in.PlayerID)
	title := strings.TrimSpace(in.Title)
	body := strings.TrimSpace(in.Body)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	tMin, tMax := s.titleBounds()
	if n := utf8.RuneCountInString(title); n < tMin || n > tMax {
		return nil, ErrInvalidTitle
	}
	bMin, bMax := s.bodyBounds()
	if n := utf8.RuneCountInString(body); n < bMin || n > bMax {
		return nil, ErrInvalidBody
	}
	count, err := s.repo.CountByPlayer(ctx, playerID)
	if err != nil {
		return nil, err
	}
	if int(count) >= s.maxMessages() {
		return nil, ErrMailboxFull
	}
	m := &Message{PlayerID: playerID, Title: title, Body: body}
	if err := s.repo.Create(ctx, m); err != nil {
		return nil, err
	}
	return m, nil
}

// List 列出玩家邮箱。
func (s *Service) List(ctx context.Context, playerID string, limit int) ([]Message, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	return s.repo.ListByPlayer(ctx, playerID, s.listLimit(limit))
}

// MarkRead 标记已读（仅本人）。
func (s *Service) MarkRead(ctx context.Context, playerID string, id uint64) error {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return ErrEmptyPlayer
	}
	return s.repo.MarkRead(ctx, id, playerID)
}
