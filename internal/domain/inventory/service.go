package inventory

import (
	"context"
	"errors"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
)

var (
	ErrEmptyPlayer   = errors.New("player_id required")
	ErrUnknownItem   = errors.New("unknown item_id")
	ErrBadQuantity   = errors.New("quantity must be > 0")
	ErrStackOverflow = errors.New("exceeds max_stack")
	ErrNotEnough     = errors.New("not enough items")
)

// Service 背包用例：发放/列表/消耗；堆叠上限读 TbItem 快照。
type Service struct {
	repo *Repository
	cfg  func() *gencfg.Tables
}

// NewService 创建服务；cfg 可为 nil（未知道具一律拒绝）。
func NewService(repo *Repository, cfg func() *gencfg.Tables) *Service {
	return &Service{repo: repo, cfg: cfg}
}

func (s *Service) items() *gencfg.ItemTable {
	if s.cfg == nil {
		return nil
	}
	t := s.cfg()
	if t == nil {
		return nil
	}
	return t.TbItem
}

func (s *Service) item(id int32) *gencfg.ItemConfig {
	tab := s.items()
	if tab == nil {
		return nil
	}
	return tab.Get(id)
}

// Grant 向玩家发放道具（受 max_stack 约束；热更后立即生效）。
func (s *Service) Grant(ctx context.Context, playerID string, itemID, qty int32) (*Stack, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	if qty <= 0 {
		return nil, ErrBadQuantity
	}
	it := s.item(itemID)
	if it == nil {
		return nil, ErrUnknownItem
	}
	cur, err := s.repo.FindStack(ctx, playerID, itemID)
	if err != nil {
		return nil, err
	}
	have := int32(0)
	if cur != nil {
		have = cur.Quantity
	}
	next := have + qty
	if next > it.MaxStack {
		return nil, ErrStackOverflow
	}
	if err := s.repo.UpsertQuantity(ctx, playerID, itemID, next); err != nil {
		return nil, err
	}
	return &Stack{PlayerID: playerID, ItemID: itemID, Quantity: next}, nil
}

// List 列出玩家背包。
func (s *Service) List(ctx context.Context, playerID string) ([]Stack, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	return s.repo.ListByPlayer(ctx, playerID)
}

// Consume 消耗道具。
func (s *Service) Consume(ctx context.Context, playerID string, itemID, qty int32) (*Stack, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	if qty <= 0 {
		return nil, ErrBadQuantity
	}
	if s.item(itemID) == nil {
		return nil, ErrUnknownItem
	}
	cur, err := s.repo.FindStack(ctx, playerID, itemID)
	if err != nil {
		return nil, err
	}
	have := int32(0)
	if cur != nil {
		have = cur.Quantity
	}
	if have < qty {
		return nil, ErrNotEnough
	}
	next := have - qty
	if err := s.repo.UpsertQuantity(ctx, playerID, itemID, next); err != nil {
		return nil, err
	}
	return &Stack{PlayerID: playerID, ItemID: itemID, Quantity: next}, nil
}
