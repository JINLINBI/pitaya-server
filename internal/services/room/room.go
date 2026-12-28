package room

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/platform/ratelimit"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/topfreegames/pitaya/v3/pkg/component"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// app 是 Room 用到的运行时子集（Groups / 推送 / serverId），便于单测注入假实现。
type app interface {
	GetServerID() string
	GroupCreate(ctx context.Context, groupName string) error
	GroupDelete(ctx context.Context, groupName string) error
	GroupAddMember(ctx context.Context, groupName, uid string) error
	GroupRemoveMember(ctx context.Context, groupName, uid string) error
	GroupMembers(ctx context.Context, groupName string) ([]string, error)
	GroupContainsMember(ctx context.Context, groupName, uid string) (bool, error)
	GroupCountMembers(ctx context.Context, groupName string) (int, error)
	GroupBroadcast(ctx context.Context, frontendType, groupName, route string, v interface{}) error
	SendPushToUsers(route string, v interface{}, uids []string, frontendType string) ([]string, error)
}

// LobbyGroup 大厅群组名（集群需 etcd Groups；单体用 Memory）。
const LobbyGroup = "lobby"

const groupName = LobbyGroup

// UserMessage 聊天消息。
type UserMessage struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// NewUser 新用户通知。
type NewUser struct {
	Content string `json:"content"`
}

// AllMembers 房间成员列表。
type AllMembers struct {
	Members []string `json:"members"`
}

// JoinResponse 进房结果。
type JoinResponse struct {
	Code   int    `json:"code"`
	Result string `json:"result"`
}

// Room 聊天房间组件（大厅 lobby + 本进程实例房）。
type Room struct {
	component.Base
	app              app
	frontendType     string // GroupBroadcast 目标前端类型
	cfg              func() *gencfg.Tables
	owned            *registry         // 本进程创建的实例房
	uidRoom          map[string]string // uid → roomID（本进程，受 instMu 保护）
	instMu           sync.Mutex        // 串行化 create/enter/exit/kick/reclaim
	chatLimit        *ratelimit.Limiter
	loc              Locator // roomId → serverId；默认内存，集群由 SetLocator 换成 etcd
	keepOnce         sync.Once
	frontendSessions sessionByUID      // 单体 frontend 会话池；成功 kick 后清目标绑定
	targetBinds      TargetBindClearer // 集群：向 connector 清目标会话绑定
}

// RateLimitedPush 聊天被限流时推给发送方的错误。
type RateLimitedPush struct {
	Code  int    `json:"code"`
	Msg   string `json:"msg"`
	Route string `json:"route"`
}

// New 创建 Room；frontendType 为 connector（集群）或本进程 server type（单体）。
// cfg 可为 nil（用内置默认限额）。loc 默认内存目录；集群应 SetLocator 为 etcd。
func New(runtime app, frontendType string, cfg func() *gencfg.Tables) *Room {
	if frontendType == "" {
		frontendType = "connector"
	}
	return &Room{
		app:          runtime,
		frontendType: frontendType,
		cfg:          cfg,
		owned:        newRegistry(),
		uidRoom:      make(map[string]string),
		loc:          NewMemoryLocator(),
	}
}

// SetLocator 设置跨进程 roomId 目录；nil 忽略。
func (r *Room) SetLocator(loc Locator) {
	if r != nil && loc != nil {
		r.loc = loc
	}
}

// SetChatLimiter 设置大厅/实例房发言限流；nil 表示不限制。
func (r *Room) SetChatLimiter(l *ratelimit.Limiter) {
	if r != nil {
		r.chatLimit = l
	}
}

func (r *Room) allowChat(s session.Session, route string) bool {
	if r.chatLimit.Allow(s.UID()) {
		return true
	}
	_ = s.Push("onError", &RateLimitedPush{Code: 429, Msg: "rate limited", Route: route})
	return false
}

func (r *Room) global() *gencfg.GlobalConfig {
	if r.cfg == nil {
		return nil
	}
	t := r.cfg()
	if t == nil {
		return nil
	}
	return t.TbGlobalConfig
}

func (r *Room) maxLobbyMembers() int {
	if g := r.global(); g != nil && g.MaxLobbyMembers > 0 {
		return int(g.MaxLobbyMembers)
	}
	return 200
}

func (r *Room) maxChatLen() int {
	if g := r.global(); g != nil && g.MaxChatMessageLen > 0 {
		return int(g.MaxChatMessageLen)
	}
	return 256
}

// Init 创建大厅 group，并按目录恢复本进程实例房。
// Recover 失败时 panic，避免进程在未恢复实例房的情况下继续接请求。
func (r *Room) Init() {
	_ = r.app.GroupCreate(context.Background(), groupName)
	if err := r.Recover(context.Background()); err != nil {
		panic(fmt.Sprintf("room recover: %v", err))
	}
}

// Join 加入大厅并推送成员列表。
// 新加入者已入组后若 GroupMembers 失败：尽量退组，失败响应不得把该玩家留在大厅。
// 原先已在大厅的再 Join 幂等成功；若随后 GroupMembers 失败也不退组：他们本来就是成员。
func (r *Room) Join(ctx context.Context) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &JoinResponse{Code: code, Result: msg}, nil
	}
	uid := s.UID()

	members, err := r.app.GroupMembers(ctx, groupName)
	if err != nil {
		return nil, err
	}
	already := false
	for _, m := range members {
		if m == uid {
			already = true
			break
		}
	}
	if !already && len(members) >= r.maxLobbyMembers() {
		return &JoinResponse{Code: 403, Result: "lobby full"}, nil
	}

	if err := r.app.GroupAddMember(ctx, groupName, uid); err != nil {
		if !errors.Is(err, constants.ErrMemberAlreadyExists) {
			return nil, err
		}
		already = true
	}
	// 单体：本进程 session 是 frontend，OnClose 可用。
	// 集群 room backend：OnClose 返回 ErrOnCloseBackend；退组由 connector SessionClose 钩子负责。
	// 已在大厅的玩家重复 Join 不再追加断线回调。
	if !already {
		if err := s.OnClose(func() {
			_ = r.app.GroupRemoveMember(context.Background(), groupName, uid)
		}); err != nil {
			// 忽略 ErrOnCloseBackend；其它错误也不阻断进房。
			_ = err
		}
	}
	members, err = r.app.GroupMembers(ctx, groupName)
	if err != nil {
		if !already {
			_ = r.app.GroupRemoveMember(ctx, groupName, uid)
		}
		return nil, err
	}
	_ = s.Push("onMembers", &AllMembers{Members: members})
	if !already {
		_ = r.app.GroupBroadcast(ctx, r.frontendType, groupName, "onNewUser", &NewUser{
			Content: fmt.Sprintf("New user: %s", uid),
		})
	}
	return &JoinResponse{Code: 200, Result: "success"}, nil
}

// Message 广播大厅聊天。须已绑定且已 room.join；展示名取自会话，忽略客户端 name 防冒充。
// 未进大厅的已绑定会话与实例房 Say 非成员一样丢弃，不广播。
func (r *Room) Message(ctx context.Context, msg *UserMessage) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		return
	}
	if !r.allowChat(s, "room.message") {
		return
	}
	uid := s.UID()
	in, err := r.app.GroupContainsMember(ctx, groupName, uid)
	if err != nil || !in {
		return
	}
	name := uid
	if v := s.Get("username"); v != nil {
		if uname, ok := v.(string); ok && strings.TrimSpace(uname) != "" {
			name = strings.TrimSpace(uname)
		}
	}
	content := strings.TrimSpace(msg.Content)
	if content == "" {
		return
	}
	if utf8.RuneCountInString(content) > r.maxChatLen() {
		return
	}
	_ = r.app.GroupBroadcast(ctx, r.frontendType, groupName, "onMessage", &UserMessage{
		Name:    name,
		Content: content,
	})
}
