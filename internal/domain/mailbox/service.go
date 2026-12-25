package mailbox

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"gorm.io/gorm"
)

var (
	ErrNotFound             = errors.New("message not found")
	ErrEmptyPlayer          = errors.New("player_id required")
	ErrInvalidTitle         = errors.New("title required (length out of range)")
	ErrInvalidBody          = errors.New("body required (length out of range)")
	ErrMailboxFull          = errors.New("mailbox full")
	ErrInvalidAttach        = errors.New("attachment item_id and quantity required together")
	ErrNoAttachment         = errors.New("no attachment")
	ErrAlreadyClaimed       = errors.New("attachment already claimed")
	ErrInventoryUnavailable = errors.New("inventory unavailable")
	ErrFriendsUnavailable   = errors.New("friends unavailable")
	ErrNotFriend            = errors.New("not friends")
)

// Service 邮箱用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo    *Repository
	inv     *inventory.Service
	friends *friends.Service
	cfg     func() *gencfg.Tables
}

// NewService 创建邮箱服务；cfg 可为 nil（用内置默认限额）。
// inv 可为 nil：无附件的 send/list/markread 仍可用；带附件的 send/claim 需要背包。
// friends 可为 nil：系统投递不校验好友；玩家发给他人时须注入，且仅接受已接受好友。
func NewService(repo *Repository, cfg func() *gencfg.Tables, inv *inventory.Service, friends *friends.Service) *Service {
	return &Service{repo: repo, inv: inv, friends: friends, cfg: cfg}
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

func (s *Service) item(id int32) *gencfg.ItemConfig {
	if s.cfg == nil {
		return nil
	}
	t := s.cfg()
	if t == nil || t.TbItem == nil {
		return nil
	}
	return t.TbItem.Get(id)
}

// SendInput 发送入参。
type SendInput struct {
	PlayerID string
	SenderID string
	Title    string
	Body     string
	ItemID   int32
	Quantity int32
}

// SendFromPlayer 玩家 mailbox.send。发给自己不需要好友模块。
// 发给他人时必须注入 friends；friends 为 nil 表示好友模块关闭，直接拒绝。
// 不可把 nil friends 交给 Send：那条路径把 nil 当成系统投递并跳过好友校验。
func (s *Service) SendFromPlayer(ctx context.Context, in SendInput) (*Message, error) {
	senderID := strings.TrimSpace(in.SenderID)
	recipientID := strings.TrimSpace(in.PlayerID)
	if senderID == "" {
		senderID = recipientID
	}
	if senderID != "" && recipientID != "" && senderID != recipientID && s.friends == nil {
		return nil, ErrFriendsUnavailable
	}
	return s.Send(ctx, in)
}

// Send 向玩家邮箱投递一条消息（示例：可由系统或其它玩法调用）。
// 带 ItemID/Quantity 时从 SenderID（缺省为 PlayerID）背包扣除，与插信同一事务；插信失败则道具回滚。
// 注入 friends 后，发给他人须为已接受好友；发给自己始终允许。nil friends 视为系统投递，不校验。
// 玩家入口请用 SendFromPlayer。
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

	hasAttach := in.ItemID != 0 || in.Quantity != 0
	if hasAttach {
		if in.ItemID == 0 || in.Quantity <= 0 {
			return nil, ErrInvalidAttach
		}
		if s.inv == nil {
			return nil, ErrInventoryUnavailable
		}
		it := s.item(in.ItemID)
		if it == nil {
			return nil, inventory.ErrUnknownItem
		}
		if in.Quantity > it.MaxStack {
			return nil, inventory.ErrStackOverflow
		}
	}

	senderID := strings.TrimSpace(in.SenderID)
	if senderID == "" {
		senderID = playerID
	}
	if err := s.ensureCanSendTo(ctx, senderID, playerID); err != nil {
		return nil, err
	}

	var out *Message
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		mail := s.repo.WithDB(tx)
		count, err := mail.CountByPlayer(ctx, playerID)
		if err != nil {
			return err
		}
		if int(count) >= s.maxMessages() {
			return ErrMailboxFull
		}
		m := &Message{PlayerID: playerID, Title: title, Body: body}
		if hasAttach {
			if _, err := s.inv.WithDB(tx).Consume(ctx, senderID, in.ItemID, in.Quantity); err != nil {
				return err
			}
			m.AttachItemID = in.ItemID
			m.AttachQty = in.Quantity
		}
		if err := mail.Create(ctx, m); err != nil {
			return err
		}
		out = m
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) ensureCanSendTo(ctx context.Context, senderID, recipientID string) error {
	if senderID == recipientID {
		return nil
	}
	if s.friends == nil {
		return nil
	}
	ok, err := s.friends.Accepted(ctx, senderID, recipientID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFriend
	}
	return nil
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

// ClaimResult 领取附件结果。
type ClaimResult struct {
	ItemID   int32
	Quantity int32
	StackQty int32
}

// Claim 领取邮件附件并入账收件人背包。无附件或重复领取失败；入账失败则领取标记回滚。
func (s *Service) Claim(ctx context.Context, playerID string, id uint64) (*ClaimResult, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	if s.inv == nil {
		return nil, ErrInventoryUnavailable
	}
	var out *ClaimResult
	err := s.retrySQLiteBusy(ctx, func() error {
		return s.repo.Transaction(ctx, func(tx *gorm.DB) error {
			mail := s.repo.WithDB(tx)
			itemID, qty, err := mail.ClaimAttachment(ctx, id, playerID)
			if err != nil {
				return err
			}
			st, err := s.inv.WithDB(tx).Grant(ctx, playerID, itemID, qty)
			if err != nil {
				return err
			}
			out = &ClaimResult{ItemID: itemID, Quantity: qty, StackQty: st.Quantity}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

const claimBusyAttempts = 16

func (s *Service) retrySQLiteBusy(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < claimBusyAttempts; attempt++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		err = fn()
		if err == nil || !sqliteBusy(err) {
			return err
		}
		delay := time.Millisecond << min(attempt, 4) // 1,2,4,8,16ms
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

func sqliteBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "deadlocked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_locked")
}
