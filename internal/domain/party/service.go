package party

import (
	"context"
	"errors"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrEmptyPlayer    = errors.New("player_id required")
	ErrEmptyInvitee   = errors.New("invitee required")
	ErrEmptyParty     = errors.New("party_id required")
	ErrEmptyRoom      = errors.New("room_id required")
	ErrSelfInvite     = errors.New("cannot invite yourself")
	ErrAlreadyInParty = errors.New("already in a party")
	ErrNotInParty     = errors.New("not in a party")
	ErrNotLeader      = errors.New("not party leader")
	ErrPartyFull      = errors.New("party full")
	ErrNoInvite       = errors.New("no invite")
	ErrPartyGone      = errors.New("party not found")
)

// Service 组队用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo *Repository
	cfg  func() *gencfg.Tables
}

// NewService 创建组队服务；cfg 可为 nil（人数上限回落默认 8）。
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

// 队伍人数与实例房上限对齐，保证全队能进同一间房。
func (s *Service) maxMembers() int {
	if g := s.global(); g != nil && g.MaxInstanceMembers > 0 {
		return int(g.MaxInstanceMembers)
	}
	return 8
}

// Create 创建队伍，调用方成为队长与唯一成员。已在其他队伍则拒绝。
func (s *Service) Create(ctx context.Context, playerID string) (*View, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	var view *View
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		repo := s.repo.WithDB(tx)
		if existing, err := repo.FindMemberByPlayer(ctx, playerID); err != nil {
			return err
		} else if existing != nil {
			return ErrAlreadyInParty
		}
		p := &Party{ID: uuid.NewString(), LeaderID: playerID}
		if err := repo.CreateParty(ctx, p); err != nil {
			return err
		}
		if err := repo.AddMember(ctx, &Member{PartyID: p.ID, PlayerID: playerID}); err != nil {
			if again, findErr := repo.FindMemberByPlayer(ctx, playerID); findErr == nil && again != nil {
				return ErrAlreadyInParty
			}
			return err
		}
		v, err := loadView(ctx, repo, p.ID)
		if err != nil {
			return err
		}
		view = v
		return nil
	})
	return view, err
}

// Invite 队长邀请尚未入队的玩家。同一队伍对同一受邀者重复邀请返回已有记录。
func (s *Service) Invite(ctx context.Context, leaderID, inviteeID string) (*Invite, error) {
	leaderID = strings.TrimSpace(leaderID)
	inviteeID = strings.TrimSpace(inviteeID)
	if leaderID == "" {
		return nil, ErrEmptyPlayer
	}
	if inviteeID == "" {
		return nil, ErrEmptyInvitee
	}
	if leaderID == inviteeID {
		return nil, ErrSelfInvite
	}
	p, err := s.partyOf(ctx, leaderID)
	if err != nil {
		return nil, err
	}
	if p.LeaderID != leaderID {
		return nil, ErrNotLeader
	}
	if other, err := s.repo.FindMemberByPlayer(ctx, inviteeID); err != nil {
		return nil, err
	} else if other != nil {
		return nil, ErrAlreadyInParty
	}
	n, err := s.repo.CountMembers(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if int(n) >= s.maxMembers() {
		return nil, ErrPartyFull
	}
	if existing, err := s.repo.FindInvite(ctx, p.ID, inviteeID); err != nil {
		return nil, err
	} else if existing != nil {
		return existing, nil
	}
	inv := &Invite{PartyID: p.ID, InviterID: leaderID, InviteeID: inviteeID}
	if err := s.repo.CreateInvite(ctx, inv); err != nil {
		if existing, findErr := s.repo.FindInvite(ctx, p.ID, inviteeID); findErr == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}
	return inv, nil
}

// Accept 受邀者凭邀请入队。已在其他队伍、满员、无邀请或队伍已解散均拒绝。
func (s *Service) Accept(ctx context.Context, playerID, partyID string) (*View, error) {
	playerID = strings.TrimSpace(playerID)
	partyID = strings.TrimSpace(partyID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	if partyID == "" {
		return nil, ErrEmptyParty
	}
	var view *View
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		repo := s.repo.WithDB(tx)
		if existing, err := repo.FindMemberByPlayer(ctx, playerID); err != nil {
			return err
		} else if existing != nil {
			if existing.PartyID == partyID {
				v, loadErr := loadView(ctx, repo, partyID)
				view = v
				return loadErr
			}
			return ErrAlreadyInParty
		}
		inv, err := repo.FindInvite(ctx, partyID, playerID)
		if err != nil {
			return err
		}
		if inv == nil {
			return ErrNoInvite
		}
		p, err := repo.FindParty(ctx, partyID)
		if err != nil {
			return err
		}
		if p == nil {
			return ErrPartyGone
		}
		n, err := repo.CountMembers(ctx, partyID)
		if err != nil {
			return err
		}
		if int(n) >= s.maxMembers() {
			return ErrPartyFull
		}
		if err := repo.AddMember(ctx, &Member{PartyID: partyID, PlayerID: playerID}); err != nil {
			if again, findErr := repo.FindMemberByPlayer(ctx, playerID); findErr == nil && again != nil {
				if again.PartyID == partyID {
					v, loadErr := loadView(ctx, repo, partyID)
					view = v
					return loadErr
				}
				return ErrAlreadyInParty
			}
			return err
		}
		if err := repo.DeleteInvitesForInvitee(ctx, playerID); err != nil {
			return err
		}
		v, err := loadView(ctx, repo, partyID)
		if err != nil {
			return err
		}
		view = v
		return nil
	})
	return view, err
}

// Get 查询当前玩家所在队伍。未入队返回 ErrNotInParty。
func (s *Service) Get(ctx context.Context, playerID string) (*View, error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return nil, ErrEmptyPlayer
	}
	p, err := s.partyOf(ctx, playerID)
	if err != nil {
		return nil, err
	}
	return loadView(ctx, s.repo, p.ID)
}

// Leave 离开队伍。队长离开则解散全队并清邀请；队员离开只删自己。
func (s *Service) Leave(ctx context.Context, playerID string) (disbanded bool, err error) {
	playerID = strings.TrimSpace(playerID)
	if playerID == "" {
		return false, ErrEmptyPlayer
	}
	err = s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		repo := s.repo.WithDB(tx)
		mem, err := repo.FindMemberByPlayer(ctx, playerID)
		if err != nil {
			return err
		}
		if mem == nil {
			return ErrNotInParty
		}
		p, err := repo.FindParty(ctx, mem.PartyID)
		if err != nil {
			return err
		}
		if p == nil {
			if err := repo.DeleteMember(ctx, mem.PartyID, playerID); err != nil {
				return err
			}
			return ErrPartyGone
		}
		if p.LeaderID == playerID {
			if err := repo.DeleteInvitesForParty(ctx, p.ID); err != nil {
				return err
			}
			if err := repo.DeleteMembers(ctx, p.ID); err != nil {
				return err
			}
			if err := repo.DeleteParty(ctx, p.ID); err != nil {
				return err
			}
			disbanded = true
			return nil
		}
		return repo.DeleteMember(ctx, p.ID, playerID)
	})
	return disbanded, err
}

// BindRoom 队长把队伍绑到一间实例房。房间是否存在由 handler 校验。
func (s *Service) BindRoom(ctx context.Context, leaderID, roomID string) (*View, error) {
	leaderID = strings.TrimSpace(leaderID)
	roomID = strings.TrimSpace(roomID)
	if leaderID == "" {
		return nil, ErrEmptyPlayer
	}
	if roomID == "" {
		return nil, ErrEmptyRoom
	}
	p, err := s.partyOf(ctx, leaderID)
	if err != nil {
		return nil, err
	}
	if p.LeaderID != leaderID {
		return nil, ErrNotLeader
	}
	if err := s.repo.SetRoomID(ctx, p.ID, roomID); err != nil {
		return nil, err
	}
	return loadView(ctx, s.repo, p.ID)
}

func (s *Service) partyOf(ctx context.Context, playerID string) (*Party, error) {
	mem, err := s.repo.FindMemberByPlayer(ctx, playerID)
	if err != nil {
		return nil, err
	}
	if mem == nil {
		return nil, ErrNotInParty
	}
	p, err := s.repo.FindParty(ctx, mem.PartyID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrPartyGone
	}
	return p, nil
}

func loadView(ctx context.Context, repo *Repository, partyID string) (*View, error) {
	p, err := repo.FindParty(ctx, partyID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrPartyGone
	}
	rows, err := repo.ListMembers(ctx, partyID)
	if err != nil {
		return nil, err
	}
	members := make([]string, 0, len(rows))
	for _, m := range rows {
		members = append(members, m.PlayerID)
	}
	return &View{ID: p.ID, LeaderID: p.LeaderID, Members: members, RoomID: p.RoomID}, nil
}
