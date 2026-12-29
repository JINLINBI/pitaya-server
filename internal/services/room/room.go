package room

import (
	"context"
	"errors"
	"fmt"
	"log"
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

// SessionLobbyJoined 记录该会话已成功 room.join，值为玩家 uid。
// 失败 Join 回滚退组失败后留下的 leftover 成员没有该标记，不能发言。
const SessionLobbyJoined = "lobby_joined"

func sessionLobbyJoined(s session.Session) bool {
	v, _ := s.Get(SessionLobbyJoined).(string)
	uid := s.UID()
	return uid != "" && v == uid
}

// rollbackLobbyJoin 回滚未成功的大厅 Join：尽量退组，并清掉可能已写到 connector 的加入标记。
// 退组或清标记推送仍失败且玩家还在 lobby 组内时踢掉会话，避免 connector 残留 lobby_joined 却能 room.message。
func (r *Room) rollbackLobbyJoin(ctx context.Context, s session.Session, err error) error {
	uid := s.UID()
	removeErr := r.app.GroupRemoveMember(ctx, groupName, uid)
	hadMarker := sessionLobbyJoined(s)
	if hadMarker {
		_ = s.Set(SessionLobbyJoined, "")
	}
	var pushErr error
	if hadMarker {
		pushErr = pushSession(ctx, s)
	}
	if removeErr != nil && !memberGone(removeErr) {
		err = withRollbackErr(err, removeErr)
	}
	if pushErr != nil {
		err = withRollbackErr(err, pushErr)
	}
	if err != nil {
		in, checkErr := r.app.GroupContainsMember(ctx, groupName, uid)
		if checkErr == nil && in {
			_ = s.Kick(ctx)
		}
	}
	return err
}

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
	leftoverRetry    leftoverRetry
	rebindRetry      map[string]struct{} // 待重试的恢复，受 instMu 保护
	leaseCleanup     leaseCleanup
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
	if err := r.app.GroupCreate(context.Background(), groupName); err != nil && !errors.Is(err, constants.ErrGroupAlreadyExists) {
		log.Printf("room: create lobby group %s failed: %v", groupName, err)
	}
	if err := r.Recover(context.Background()); err != nil {
		panic(fmt.Sprintf("room recover: %v", err))
	}
}

// Join 加入大厅并推送成员列表。
// 成功加入后在会话上记录 SessionLobbyJoined 并推到 connector。
// 新加入者或 leftover 成员入组后若 GroupMembers 或会话推送失败：尽量退组并清掉加入标记。
// 调用前已成功加入且仍在组内的玩家再 Join 幂等成功；若随后 GroupMembers 失败也不退组。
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
	rejoin := already && sessionLobbyJoined(s)
	// 单体：本进程 session 是 frontend，OnClose 可用。
	// 集群 room backend：OnClose 返回 ErrOnCloseBackend；退组由 connector SessionClose 钩子负责。
	// 已成功加入大厅的玩家重复 Join 不再追加断线回调；leftover 成员重试仍按新加入处理。
	if !rejoin {
		if err := s.OnClose(func() {
			leaveGroupOnClose(r.app, groupName, uid)
		}); err != nil {
			// 忽略 ErrOnCloseBackend；其它错误也不阻断进房。
			_ = err
		}
	}
	members, err = r.app.GroupMembers(ctx, groupName)
	if err != nil {
		if !rejoin {
			err = r.rollbackLobbyJoin(ctx, s, err)
		}
		return nil, err
	}
	if !rejoin {
		err := s.Set(SessionLobbyJoined, uid)
		if err == nil {
			err = pushSession(ctx, s)
		}
		if err != nil {
			return nil, r.rollbackLobbyJoin(ctx, s, err)
		}
	}
	_ = s.Push("onMembers", &AllMembers{Members: members})
	if !rejoin {
		_ = r.app.GroupBroadcast(ctx, r.frontendType, groupName, "onNewUser", &NewUser{
			Content: fmt.Sprintf("New user: %s", uid),
		})
	}
	return &JoinResponse{Code: 200, Result: "success"}, nil
}

// Message 广播大厅聊天。须已绑定且已 room.join；展示名取自会话，忽略客户端 name 防冒充。
// 未成功进大厅的已绑定会话与实例房 Say 非成员一样丢弃，不广播。
// 失败 Join 回滚后仍留在 lobby 组内的 leftover 成员没有 SessionLobbyJoined，同样丢弃。
func (r *Room) Message(ctx context.Context, msg *UserMessage) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		return
	}
	if !r.allowChat(s, "room.message") {
		return
	}
	if !sessionLobbyJoined(s) {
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
