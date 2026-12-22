package room

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/google/uuid"
)

const (
	defaultMaxInstanceMembers = 8
	defaultMaxRoomsPerProcess = 64
)

func (r *Room) maxInstanceMembers() int {
	if g := r.global(); g != nil && g.MaxInstanceMembers > 0 {
		return int(g.MaxInstanceMembers)
	}
	return defaultMaxInstanceMembers
}

func (r *Room) maxRoomsPerProcess() int {
	if g := r.global(); g != nil && g.MaxRoomsPerProcess > 0 {
		return int(g.MaxRoomsPerProcess)
	}
	return defaultMaxRoomsPerProcess
}

// CreateReq 创建实例房（可空）。
type CreateReq struct{}

// CreateResponse 创建结果；serverId 供后续 enter/say/exit 粘性路由。
type CreateResponse struct {
	Code     int    `json:"code"`
	Result   string `json:"result"`
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// EnterReq 加入实例房（须带创建时返回的 serverId）。
type EnterReq struct {
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// ExitReq 离开实例房。
type ExitReq struct {
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
}

// SayReq 实例房内发言。
type SayReq struct {
	RoomID   string `json:"roomId"`
	ServerID string `json:"serverId"`
	Content  string `json:"content"`
}

func sessionInstRoomID(s interface{ Get(string) interface{} }) string {
	if v := s.Get(SessionInstRoomID); v != nil {
		if id, ok := v.(string); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// reclaimIfEmpty 在 instMu 下调用：仅当成员计数明确为 0 时删 Group 并丢掉 registry。
// GroupCountMembers 出错时不删（避免瞬时 etcd 故障误杀有人房间）。
func (r *Room) reclaimIfEmpty(ctx context.Context, roomID string) {
	if roomID == "" || !r.owned.has(roomID) {
		return
	}
	group := InstanceGroup(roomID)
	n, err := r.app.GroupCountMembers(ctx, group)
	if err != nil || n > 0 {
		return
	}
	_ = r.app.GroupDelete(ctx, group)
	r.owned.remove(roomID)
}

func (r *Room) reclaimEmptyOwned(ctx context.Context) {
	for _, id := range r.owned.ids() {
		r.reclaimIfEmpty(ctx, id)
	}
}

// clearStaleUID 若 uidRoom 指向的房已明确不含该 uid，清掉陈旧映射（断线退组后）。
// GroupContainsMember 出错时保留映射（避免瞬时故障误放行二次进房）。
func (r *Room) clearStaleUID(ctx context.Context, uid string) {
	rid, ok := r.uidRoom[uid]
	if !ok || rid == "" {
		return
	}
	in, err := r.app.GroupContainsMember(ctx, InstanceGroup(rid), uid)
	if err != nil {
		return
	}
	if !in {
		delete(r.uidRoom, uid)
	}
}

// Create 在本进程创建实例房，创建者自动入房。集群下须经 sticky 路由带回的 serverId 访问。
// 创建者随后断开只会退组成员，不会删空房（供他人 enter）。
func (r *Room) Create(ctx context.Context, _ *CreateReq) (*CreateResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		return &CreateResponse{Code: 401, Result: "not logged in"}, nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	uid := s.UID()
	r.clearStaleUID(ctx, uid)
	if cur := sessionInstRoomID(s); cur != "" {
		return &CreateResponse{Code: 409, Result: "already in a room"}, nil
	}
	if rid, ok := r.uidRoom[uid]; ok && rid != "" {
		return &CreateResponse{Code: 409, Result: "already in a room"}, nil
	}

	if r.owned.len() >= r.maxRoomsPerProcess() {
		r.reclaimEmptyOwned(ctx)
	}

	roomID := uuid.NewString()
	group := InstanceGroup(roomID)

	if err := r.app.GroupCreate(ctx, group); err != nil {
		return nil, err
	}
	if !r.owned.tryPut(roomID, r.maxRoomsPerProcess()) {
		_ = r.app.GroupDelete(ctx, group)
		return &CreateResponse{Code: 503, Result: "room capacity reached"}, nil
	}
	if err := r.app.GroupAddMember(ctx, group, uid); err != nil {
		r.owned.remove(roomID)
		_ = r.app.GroupDelete(ctx, group)
		return nil, err
	}
	r.uidRoom[uid] = roomID
	serverID := r.app.GetServerID()
	_ = s.Set(SessionInstRoomID, roomID)
	_ = s.Set(SessionInstServerID, serverID)
	_ = s.PushToFront(ctx)
	if err := s.OnClose(func() {
		_ = r.app.GroupRemoveMember(context.Background(), group, uid)
	}); err != nil {
		_ = err
	}

	members, err := r.app.GroupMembers(ctx, group)
	if err != nil {
		return nil, err
	}
	_ = s.Push("onMembers", &AllMembers{Members: members})
	return &CreateResponse{
		Code:     200,
		Result:   "success",
		RoomID:   roomID,
		ServerID: serverID,
	}, nil
}

// Enter 加入已有实例房；仅 owner 进程持有该 roomId，否则 404（证明 sticky）。
func (r *Room) Enter(ctx context.Context, req *EnterReq) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		return &JoinResponse{Code: 401, Result: "not logged in"}, nil
	}
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" {
		return &JoinResponse{Code: 400, Result: "roomId required"}, nil
	}
	if want := strings.TrimSpace(req.ServerID); want != "" && want != r.app.GetServerID() {
		return &JoinResponse{Code: 404, Result: "serverId mismatch"}, nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	uid := s.UID()
	r.clearStaleUID(ctx, uid)
	if cur := sessionInstRoomID(s); cur != "" && cur != roomID {
		return &JoinResponse{Code: 409, Result: "already in a room"}, nil
	}
	if rid, ok := r.uidRoom[uid]; ok && rid != "" && rid != roomID {
		return &JoinResponse{Code: 409, Result: "already in a room"}, nil
	}
	if !r.owned.has(roomID) {
		return &JoinResponse{Code: 404, Result: "room not on this server"}, nil
	}

	group := InstanceGroup(roomID)
	members, err := r.app.GroupMembers(ctx, group)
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
	if !already && len(members) >= r.maxInstanceMembers() {
		return &JoinResponse{Code: 403, Result: "room full"}, nil
	}
	if err := r.app.GroupAddMember(ctx, group, uid); err != nil {
		return nil, err
	}
	r.uidRoom[uid] = roomID
	serverID := r.app.GetServerID()
	_ = s.Set(SessionInstRoomID, roomID)
	_ = s.Set(SessionInstServerID, serverID)
	_ = s.PushToFront(ctx)

	if err := s.OnClose(func() {
		_ = r.app.GroupRemoveMember(context.Background(), group, uid)
	}); err != nil {
		_ = err
	}

	members, err = r.app.GroupMembers(ctx, group)
	if err != nil {
		return nil, err
	}
	_ = s.Push("onMembers", &AllMembers{Members: members})
	_ = r.app.GroupBroadcast(ctx, r.frontendType, group, "onNewUser", &NewUser{
		Content: fmt.Sprintf("New user: %s", uid),
	})
	return &JoinResponse{Code: 200, Result: "success"}, nil
}

// Exit 离开实例房；须是该房成员；仅当退出的是会话当前房时清 session。
// 显式 exit 且空房时才回收 Group / registry。
func (r *Room) Exit(ctx context.Context, req *ExitReq) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		return &JoinResponse{Code: 401, Result: "not logged in"}, nil
	}
	cur := sessionInstRoomID(s)
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" {
		roomID = cur
	}
	if roomID == "" {
		return &JoinResponse{Code: 400, Result: "roomId required"}, nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	if !r.owned.has(roomID) {
		return &JoinResponse{Code: 404, Result: "room not on this server"}, nil
	}
	uid := s.UID()
	group := InstanceGroup(roomID)
	in, err := r.app.GroupContainsMember(ctx, group, uid)
	if err != nil {
		return nil, err
	}
	if !in {
		// 已不在组内：若 session 仍记着本房，清掉陈旧标记（幂等 exit），避免永久 409。
		if cur == roomID {
			if r.uidRoom[uid] == roomID {
				delete(r.uidRoom, uid)
			}
			_ = s.Set(SessionInstRoomID, "")
			_ = s.Set(SessionInstServerID, "")
			_ = s.PushToFront(ctx)
			return &JoinResponse{Code: 200, Result: "success"}, nil
		}
		return &JoinResponse{Code: 403, Result: "not in room"}, nil
	}
	_ = r.app.GroupRemoveMember(ctx, group, uid)
	if r.uidRoom[uid] == roomID {
		delete(r.uidRoom, uid)
	}
	if cur == roomID {
		_ = s.Set(SessionInstRoomID, "")
		_ = s.Set(SessionInstServerID, "")
		_ = s.PushToFront(ctx)
	}
	r.reclaimIfEmpty(ctx, roomID)
	return &JoinResponse{Code: 200, Result: "success"}, nil
}

// Say 实例房聊天（仅 owner 进程，且调用者须在房内）。
func (r *Room) Say(ctx context.Context, req *SayReq) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		return
	}
	if !r.allowChat(s, "room.say") {
		return
	}
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" || !r.owned.has(roomID) {
		return
	}
	uid := s.UID()
	group := InstanceGroup(roomID)
	ok, err := r.app.GroupContainsMember(ctx, group, uid)
	if err != nil || !ok {
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return
	}
	if utf8.RuneCountInString(content) > r.maxChatLen() {
		return
	}
	name := uid
	if v := s.Get("username"); v != nil {
		if uname, ok := v.(string); ok && strings.TrimSpace(uname) != "" {
			name = strings.TrimSpace(uname)
		}
	}
	_ = r.app.GroupBroadcast(ctx, r.frontendType, group, "onMessage", &UserMessage{
		Name:    name,
		Content: content,
	})
}
